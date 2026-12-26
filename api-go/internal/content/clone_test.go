package content

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Port of the allowlist half of internal/content: every refusal
// carries its own exact wording, and the ONLY way a file:// URL passes is the
// code-level switch (the same argument CloneOptions.AllowFileUrl makes in TS —
// no request body can set it).

const refusedSuffix = "only https:// and ssh:// remotes are allowed " +
	"(git@host:path is accepted as ssh). file://, git://, http:// and git's ext:: transport are refused."

func TestAssertAllowedRepoURLAccepts(t *testing.T) {
	for _, url := range []string{
		"https://github.com/org/repo.git",
		"https://example.invalid/x",
		"ssh://git@github.com:22/org/repo.git",
		"git@github.com:org/repo.git",          // scp-like ssh spelling
		"user.name_host@example.co.uk:a/b.git", // the scp char classes, generously
	} {
		if err := AssertAllowedRepoURL(url); err != nil {
			t.Errorf("AssertAllowedRepoURL(%q) = %v, want nil", url, err)
		}
	}
}

func TestAssertAllowedRepoURLEmpty(t *testing.T) {
	for _, url := range []string{"", "   ", "\t\n"} {
		err := AssertAllowedRepoURL(url)
		if err == nil || err.Error() != "Refusing to clone: the repository URL is empty." {
			t.Errorf("empty-URL wording for %q = %v", url, err)
		}
	}
}

func TestAssertAllowedRepoURLUnsafeChars(t *testing.T) {
	for _, url := range []string{
		"https://example.com/a b",  // space is code point 0x20 — unsafe by its own check
		"https://example.com/a\nb", // log forging
		"https://github.com/org/repo.git\t",
		"https://example.com/a\x7fb", // DEL
	} {
		err := AssertAllowedRepoURL(url)
		if err == nil || err.Error() != "Refusing to clone: the repository URL contains whitespace or control characters." {
			t.Errorf("unsafe-char wording for %q = %v", url, err)
		}
	}
}

func TestAssertAllowedRepoURLLeadingDash(t *testing.T) {
	err := AssertAllowedRepoURL("-u./petr")
	want := `Refusing to clone -u./petr: a repository URL may not begin with "-".`
	if err == nil || err.Error() != want {
		t.Errorf("leading-dash wording = %v, want %q", err, want)
	}
}

func TestAssertAllowedRepoURLRefusesTransports(t *testing.T) {
	cases := map[string]string{
		"file:///etc/passwd":    "",
		"git://host/repo.git":   "",
		"http://host/repo.git":  "",
		"ext::sh.exe":           "", // no spaces, so it reaches the scheme check
		"/home/user/local-repo": "", // bare local path: never allowed, switch or not
		"HTTPS://GITHUB.COM/X":  "", // scheme lowercases for the list, NOT for the prefix test
		"https:/example.com/x":  "",
		"git@github.com://etc":  "", // scp-like but '//' after the colon — git treats that as a URL, not ssh
		"user@host:":            "", // nothing after the colon
		"@host:path":            "", // empty user part
	}
	for url := range cases {
		err := AssertAllowedRepoURL(url)
		want := "Refusing to clone " + url + ": " + refusedSuffix
		if err == nil || err.Error() != want {
			t.Errorf("refusal wording for %q =\n  %v\nwant\n  %s", url, err, want)
		}
	}
}

func TestAssertAllowedRepoURLFileSwitch(t *testing.T) {
	// The internal switch: file:// passes for that caller ONLY — and the
	// refusal wording tells them so. A bare path still does not pass.
	if err := assertAllowedRepoURL("file:///srv/bare.git", true); err != nil {
		t.Errorf("allowFileUrl should accept file://, got %v", err)
	}
	err := assertAllowedRepoURL("git://host/repo.git", true)
	want := "Refusing to clone git://host/repo.git: only https:// and ssh:// remotes are allowed " +
		"(git@host:path is accepted as ssh), plus file:// for this internal caller. " +
		"file://, git://, http:// and git's ext:: transport are refused."
	if err == nil || err.Error() != want {
		t.Errorf("switch-on refusal wording =\n  %v\nwant\n  %s", err, want)
	}
	if err := assertAllowedRepoURL("/home/user/local-repo", true); err == nil {
		t.Error("allowFileUrl must not accept a bare local path")
	}
}

// ---------------------------------------------------------------------------
// Cloning for real. Hermetic like internal/content: file:// bare
// repos, no network — which is exactly what AllowFileUrl exists for.
// ---------------------------------------------------------------------------

func gitAvailable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// newBareRepo makes a bare repo with one commit, on `branch` (empty = the
// git default), and returns its file:// URL.
func newBareRepo(t *testing.T, branch string) string {
	t.Helper()
	gitAvailable(t)
	work := t.TempDir()
	runGitTest(t, work, "-c", "user.email=test@example.com", "-c", "user.name=Test",
		"init", "--initial-branch="+pick(branch, "main"), ".")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, work, "-c", "user.email=test@example.com", "-c", "user.name=Test", "add", ".")
	runGitTest(t, work, "-c", "user.email=test@example.com", "-c", "user.name=Test", "commit", "-m", "one")

	bare := filepath.Join(t.TempDir(), "remote.git")
	args := []string{"clone", "--bare", work, bare}
	runGitTest(t, "", args...)
	return "file://" + bare
}

func pick(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestCloneCourseRepoClonesAndResolvesHead(t *testing.T) {
	urlValue := newBareRepo(t, "")
	cloned, err := CloneCourseRepo(urlValue, CloneOptions{AllowFileUrl: true})
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	defer RemoveClone(cloned.Dir)

	if _, err := os.Stat(filepath.Join(cloned.Dir, "README.md")); err != nil {
		t.Errorf("working tree missing README.md: %v", err)
	}
	if len(cloned.Commit) != 40 || strings.TrimLeft(cloned.Commit, "0123456789abcdef") != "" {
		t.Errorf("commit = %q, want a sha-1 hex string", cloned.Commit)
	}

	head := exec.Command("git", "-C", strings.TrimPrefix(urlValue, "file://"),
		"rev-parse", "HEAD")
	out, err := head.Output()
	if err != nil || strings.TrimSpace(string(out)) != cloned.Commit {
		t.Errorf("commit %q != remote HEAD %q (%v)", cloned.Commit, out, err)
	}
}

// The documented fallback: a repo whose default branch is not literally
// "main" clones fine when no ref was requested — and an EXPLICIT ref that
// does not exist still fails.
func TestCloneCourseRepoFallsBackToDefaultBranch(t *testing.T) {
	urlValue := newBareRepo(t, "master")

	cloned, err := CloneCourseRepo(urlValue, CloneOptions{AllowFileUrl: true})
	if err != nil {
		t.Fatalf("fallback clone: %v", err)
	}
	RemoveClone(cloned.Dir)

	wanted := "does-not-exist"
	if _, err := CloneCourseRepo(urlValue, CloneOptions{Ref: &wanted, AllowFileUrl: true}); err == nil {
		t.Fatal("explicit missing ref must fail, not fall back")
	} else if !strings.Contains(err.Error(), "git clone failed (exit ") {
		t.Errorf("unexpected error for explicit missing ref: %v", err)
	}
}

func TestCloneCourseRepoRefusesBeforeTouchingDisk(t *testing.T) {
	before := tempDirCount(t)
	if _, err := CloneCourseRepo("file:///etc/passwd", CloneOptions{}); err == nil {
		t.Fatal("route-style caller (no AllowFileUrl) must refuse file://")
	}
	if after := tempDirCount(t); after != before {
		t.Errorf("refused clone created %d temp dirs", after-before)
	}
}

func TestCloneCourseRepoSizeCapCleansUp(t *testing.T) {
	urlValue := newBareRepo(t, "")
	before := tempDirCount(t)
	oneByte := int64(1)
	_, err := CloneCourseRepo(urlValue, CloneOptions{AllowFileUrl: true, MaxBytes: &oneByte})
	if err == nil {
		t.Fatal("a 1-byte cap must abort the clone")
	}
	var limitErr *CloneLimitError
	if !errors.As(err, &limitErr) || !strings.Contains(err.Error(), "-byte size cap") {
		t.Errorf("want a CloneLimitError about the size cap, got %T: %v", err, err)
	}
	if after := tempDirCount(t); after != before {
		t.Errorf("size-cap failure left temp dirs behind (%d new)", after-before)
	}
}

func tempDirCount(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "learn-clone-") {
			n++
		}
	}
	return n
}

func TestRemoveCloneIsIdempotent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	if err := RemoveClone(dir); err != nil {
		t.Errorf("removing a missing directory must be silent: %v", err)
	}
}

func TestAURLFromAUserReachesOnlyThePublicInternet(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "[::1]", "10.0.0.7", "192.168.1.20:3000", "169.254.169.254", "[::ffff:10.0.0.7]", "localhost"} { // sensitive-ok: example addresses
		_, err := CloneCourseRepo("https://"+host+"/a/b.git", CloneOptions{PublicOnly: true})
		if err == nil || !strings.Contains(err.Error(), "not on the public internet") {
			t.Errorf("%s: %v, want a refusal", host, err)
		}
	}
	if err := assertPublicHost(t.Context(), "https://1.1.1.1/a/b.git"); err != nil {
		t.Errorf("a public address: %v", err)
	}
	if err := assertPublicHost(t.Context(), "https://nowhere.invalid/a.git"); err == nil {
		t.Error("a host that does not exist is accepted")
	}
}
