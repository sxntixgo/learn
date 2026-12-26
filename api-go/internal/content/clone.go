package content

// Go port of the retired Node implementation — cloning an untrusted repo URL.
//
// This is the one place in this service that spawns a program from
// user-supplied input, so it keeps all three of Node's defenses: (1) a URL
// allowlist that refuses file://, ext:: and flag-shaped strings before git
// ever runs; (2) argv only — never a shell — with `--` ending the options
// (belt-and-braces behind the allowlist); (3) hard limits on time and size so
// a hostile remote cannot pin a request handler or fill the disk. Output is
// captured, capped at 4096 bytes, and folded into error messages — never
// echoed to stdout/stderr, because that message can carry a token out of an
// ssh URL.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultCloneTimeoutMs = int64(120_000) // 2 minutes: a shallow clone of a docs repo is seconds; anything past this is pathological
	defaultMaxCloneBytes  = int64(256) << 20
	defaultSizePollMs     = int64(250)

	maxCapturedOutput = 4096
	tempPrefix        = "learn-clone-"
	defaultRef        = "main"
	defaultSSHCommand = "ssh -oBatchMode=yes" // never let ssh block on a prompt an HTTP request cannot answer
)

// CloneLimitError marks an abort caused by one of the resource limits rather
// than by git itself. It gates the main->default-branch fallback: a failed
// attempt that ran out of time or space must not be retried as a branch-name
// problem (Node's `err instanceof CloneLimitError`).
type CloneLimitError struct{ Msg string }

func (e *CloneLimitError) Error() string { return e.Msg }

// ClonedRepo mirrors the ClonedRepo interface in clone.ts. The caller owns
// Dir and MUST RemoveClone it once done — this function only guarantees its
// OWN temp directory is gone if cloning itself failed.
type ClonedRepo struct {
	Dir    string
	Commit string
}

// CloneOptions mirrors CloneOptions. AllowFileUrl is INTERNAL, NOT A SETTING:
// a Go argument no repo URL, manifest field, request body or config file can
// reach. Any handler taking a URL from a user must simply never set it.
type CloneOptions struct {
	Ref          *string
	TimeoutMs    *int64
	MaxBytes     *int64
	SizePollMs   *int64
	AllowFileUrl bool
	// PublicOnly refuses a host on this machine or its network. An admin may
	// import from a git server at home; for everybody else a URL typed into the
	// app must not become a request to a neighbour of the server.
	PublicOnly bool
}

// assertPublicHost refuses a URL whose host has an address that is not public.
func assertPublicHost(ctx context.Context, repoURL string) error {
	u, err := url.Parse(repoURL)
	if err != nil {
		return errors.New("Refusing to clone: the repository URL is not valid.")
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return fmt.Errorf("Refusing to clone: the host %s was not found.", u.Hostname())
	}
	for _, addr := range addrs {
		if addr = addr.Unmap(); !addr.IsGlobalUnicast() || addr.IsPrivate() {
			return fmt.Errorf("Refusing to clone: %s is not on the public internet. An admin can import from there.", u.Hostname())
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// The allowlist
// ---------------------------------------------------------------------------

// AssertAllowedRepoURL refuses any repo URL that is not an https:// or ssh://
// remote (or the scp-like git@host:path spelling of ssh). Explicitly refused,
// each for its own reason: file:// and bare local paths (arbitrary local
// filesystem read), ext:: (git's ext transport RUNS A COMMAND), git:// and
// http:// (unauthenticated plaintext), and anything starting with '-' (never
// reaches git as an option thanks to `--` and argv-only spawning, but a
// URL-shaped flag is hostile input regardless). The exported form cannot
// permit file:// — that switch exists only for the hermetic test suites.
func AssertAllowedRepoURL(url string) error { return assertAllowedRepoURL(url, false) }

func assertAllowedRepoURL(url string, allowFileUrl bool) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("Refusing to clone: the repository URL is empty.")
	}
	for _, r := range url {
		// Whitespace or a C0/DEL control character: a newline in a repo URL
		// would let it forge extra lines in an operator's log.
		if r <= 0x20 || r == 0x7f {
			return errors.New("Refusing to clone: the repository URL contains whitespace or control characters.")
		}
	}
	if strings.HasPrefix(url, "-") {
		return fmt.Errorf(`Refusing to clone %s: a repository URL may not begin with "-".`, url)
	}

	scheme, hasScheme := schemeOf(url)
	if !hasScheme {
		if scpLike(url) {
			return nil // git@host:path — ssh
		}
		return refusedURL(url, allowFileUrl)
	}
	if allowFileUrl && scheme == "file" && strings.HasPrefix(url, "file://") {
		return nil
	}
	if (scheme == "https" || scheme == "ssh") && strings.HasPrefix(url, scheme+"://") {
		return nil
	}
	return refusedURL(url, allowFileUrl)
}

func refusedURL(url string, allowFileUrl bool) error {
	extra := ""
	if allowFileUrl {
		extra = ", plus file:// for this internal caller"
	}
	return fmt.Errorf("Refusing to clone %s: only https:// and ssh:// remotes are allowed "+
		"(git@host:path is accepted as ssh)%s. file://, git://, http:// and git's ext:: transport are refused.",
		url, extra)
}

// schemeOf is /^([A-Za-z][A-Za-z0-9+.-]*):/ lowercased, ok=false if no match.
func schemeOf(url string) (string, bool) {
	if url == "" || !isASCIILetter(url[0]) {
		return "", false
	}
	for i := 1; i < len(url); i++ {
		c := url[i]
		if c == ':' {
			return strings.ToLower(url[:i]), true
		}
		if !(isASCIILetter(c) || isDigit(c) || c == '+' || c == '.' || c == '-') {
			return "", false
		}
	}
	return "", false
}

// scpLike is the port of /^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:(?!\/\/)\S+$/ —
// RE2 has no lookahead, so this checks the shape by hand.
func scpLike(url string) bool {
	at := strings.IndexByte(url, '@')
	if at < 1 {
		return false // missing or empty user part ('+' needs one character)
	}
	colon := strings.IndexByte(url[at+1:], ':')
	if colon < 0 {
		return false // no ':' separating host from path
	}
	host := url[at+1 : at+1+colon]
	if host == "" || !allScpChars(host) {
		return false // empty or wrong-charset host part
	}
	for i := 0; i < at; i++ {
		if !isScpChar(url[i]) {
			return false
		}
	}
	path := url[at+2+colon:] // everything after the ':' at absolute position at+1+colon
	if strings.HasPrefix(path, "//") || path == "" {
		return false // (?!//) plus \S+ needing at least one character
	}
	for _, r := range path {
		if r <= 0x20 || r == 0x7f || jsSpace(r) {
			return false
		}
	}
	return true
}

func allScpChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isScpChar(s[i]) {
			return false
		}
	}
	return true
}

func isScpChar(c byte) bool {
	return isASCIILetter(c) || isDigit(c) || c == '.' || c == '_' || c == '-'
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool       { return c >= '0' && c <= '9' }

// jsSpace covers the Unicode whitespace JavaScript's \s matches that the
// unsafe-character filter above does not already reject (everything up to
// 0x20 fails there; these do not).
func jsSpace(r rune) bool {
	switch r {
	case 0x00a0, 0x1680, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// ---------------------------------------------------------------------------
// Cloning
// ---------------------------------------------------------------------------

// CloneCourseRepo clones a repository at --depth 1 into a fresh temporary
// directory and resolves the commit it landed on. The three limits: scheme
// allowlist (enforced twice — here and by GIT_ALLOW_PROTOCOL, which also
// covers transports a redirect or submodule might reach for), timeout (killed
// by process GROUP: git delegates to git-remote-https/ssh, and killing only
// the parent leaves those holding the socket) and size cap (the tree is
// measured WHILE git runs; an exact ceiling is not promised — the real bound
// is maxBytes plus whatever fits in one poll interval).
func CloneCourseRepo(repoURL string, opts CloneOptions) (ClonedRepo, error) {
	if err := assertAllowedRepoURL(repoURL, opts.AllowFileUrl); err != nil {
		return ClonedRepo{}, err // refuse BEFORE creating anything on disk
	}
	if opts.PublicOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := assertPublicHost(ctx, repoURL); err != nil {
			return ClonedRepo{}, err
		}
	}

	limits := cloneLimits{
		timeoutMs:  derefInt64(opts.TimeoutMs, defaultCloneTimeoutMs),
		maxBytes:   derefInt64(opts.MaxBytes, defaultMaxCloneBytes),
		sizePollMs: derefInt64(opts.SizePollMs, defaultSizePollMs),
		env:        gitEnv(opts.AllowFileUrl, opts.PublicOnly),
	}

	dir, err := os.MkdirTemp("", tempPrefix)
	if err != nil {
		return ClonedRepo{}, err
	}
	cloned, cloneErr := func() (ClonedRepo, error) {
		firstRef := derefString(opts.Ref, defaultRef)
		_, err := runGit(cloneArgs(repoURL, dir, &firstRef), limits, &dir)
		if err != nil {
			if opts.Ref != nil {
				return ClonedRepo{}, err // an explicitly requested ref that fails is never silently substituted
			}
			var limitErr *CloneLimitError
			if errors.As(err, &limitErr) {
				return ClonedRepo{}, err // a limit was hit, not a missing branch; retrying would spend the budget twice
			}
			// Sensible fallback: "main" was only our guess. Re-clone into a
			// clean directory with no --branch so git resolves whatever HEAD
			// actually points at instead of us guessing a second name.
			if rmErr := RemoveClone(dir); rmErr != nil {
				return ClonedRepo{}, rmErr
			}
			dir, err = os.MkdirTemp("", tempPrefix)
			if err != nil {
				return ClonedRepo{}, err
			}
			if _, err := runGit(cloneArgs(repoURL, dir, nil), limits, &dir); err != nil {
				return ClonedRepo{}, err
			}
		}
		// What we actually checked out, for courses.imported_commit and
		// import_runs.commit_sha. With the fallback this may not be "main".
		stdout, err := runGit([]string{"-C", dir, "rev-parse", "HEAD"}, limits, nil)
		if err != nil {
			return ClonedRepo{}, err
		}
		return ClonedRepo{Dir: dir, Commit: strings.TrimSpace(stdout)}, nil
	}()
	if cloneErr != nil {
		// Design §4 requires no content left on disk after a failed import;
		// that is what keeps the app container disposable.
		if rmErr := RemoveClone(dir); rmErr != nil {
			return ClonedRepo{}, errors.Join(cloneErr, rmErr)
		}
		return ClonedRepo{}, cloneErr
	}
	return cloned, nil
}

func cloneArgs(url, dest string, ref *string) []string {
	// argv only — never a shell — so nothing in url is shell syntax; `--`
	// separates options from the repository argument so a URL cannot be read
	// as a flag. Node's order: clone --quiet --depth 1 [--branch R
	// --single-branch] -- url dest.
	args := []string{"clone", "--quiet", "--depth", "1"}
	if ref != nil {
		args = append(args, "--branch", *ref, "--single-branch")
	}
	return append(args, "--", url, dest)
}

type cloneLimits struct {
	timeoutMs  int64
	maxBytes   int64
	sizePollMs int64
	env        []string
}

func gitEnv(allowFileUrl, publicOnly bool) []string {
	protocols := "https"
	if allowFileUrl {
		protocols += ":file" // the internal switch only — user callers get https:ssh and nothing else
	}
	sshCommand, hadSSH := os.LookupEnv("GIT_SSH_COMMAND")
	if !hadSSH {
		sshCommand = defaultSSHCommand
	}
	env := os.Environ()
	if publicOnly { // a redirect could lead to where the first URL may not
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.followRedirects", "GIT_CONFIG_VALUE_0=false")
	}
	return append(env,
		// Belt to assertAllowedRepoURL's braces, reaching further: this also
		// governs transports pulled in by an HTTP redirect or a submodule URL.
		"GIT_ALLOW_PROTOCOL="+protocols,
		// A remote that demands credentials must fail, not sit on a prompt.
		"GIT_TERMINAL_PROMPT=0",
		"GIT_SSH_COMMAND="+sshCommand,
	)
}

// runGit runs git under the timeout and — when watchDir is given — under the
// size cap too, killing the whole process group either way (git spawns ssh
// and git-remote-https children). It returns captured stdout.
func runGit(args []string, limits cloneLimits, watchDir *string) (string, error) {
	cmd := exec.Command("git", args...) // spawn with an argument array — never a shell
	cmd.Env = limits.env
	setProcGroup(cmd) // own process group, so the kill takes the transport helpers down too

	var stdout, stderr cappedBuf
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Stdin = nil

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("failed to run git: %w", err) // child 'error' event equivalent (git missing, fork failure)
	}

	var mu sync.Mutex
	var aborted *CloneLimitError
	setAborted := func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		if aborted == nil { // Node's `aborted ??=` — the first limit to fire owns the error
			aborted = &CloneLimitError{msg}
		}
	}
	abortErr := func() *CloneLimitError {
		mu.Lock()
		defer mu.Unlock()
		return aborted
	}

	killTree := func() { killProcGroup(cmd, syscall.SIGKILL) }

	timeout := time.AfterFunc(time.Duration(limits.timeoutMs)*time.Millisecond, func() {
		setAborted(fmt.Sprintf("git %s timed out after %dms and was killed — the remote is unreachable or hung.", args[0], limits.timeoutMs))
		killTree()
	})
	defer timeout.Stop()

	var pollStop chan struct{}
	if watchDir != nil {
		pollStop = make(chan struct{})
		go func() {
			ticker := time.NewTicker(time.Duration(limits.sizePollMs) * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-pollStop:
					return
				case <-ticker.C:
					if abortErr() != nil {
						continue // Node's `if (measuring || aborted) return`
					}
					size, err := DirectorySizeBytes(*watchDir)
					if err != nil {
						continue // the directory is being rewritten underneath us; a later poll settles it
					}
					if size > limits.maxBytes {
						setAborted(fmt.Sprintf("Clone aborted: the repository exceeds the %d-byte size cap (reached %d bytes) and was killed mid-clone.", limits.maxBytes, size))
						killTree()
					}
				}
			}
		}()
	}

	waitErr := cmd.Wait() // also waits for the output copies to finish
	if pollStop != nil {
		close(pollStop) // Node's cleanup() in the 'close' handler: stop sampling; the exit state is judged by the final check below
	}

	if err := abortErr(); err != nil {
		return "", err
	}
	if waitErr != nil {
		code := exitCode(waitErr)
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "no output"
		}
		return "", fmt.Errorf("git %s failed (exit %d): %s", args[0], code, msg)
	}

	// A repo can finish cloning between two polls; re-check once at the end so
	// "small until the last moment" is not a way through the cap.
	if watchDir != nil {
		size, err := DirectorySizeBytes(*watchDir)
		if err != nil {
			return "", err
		}
		if size > limits.maxBytes {
			return "", &CloneLimitError{fmt.Sprintf("Clone aborted: the repository exceeds the %d-byte size cap (%d bytes).", limits.maxBytes, size)}
		}
	}
	return stdout.String(), nil
}

func exitCode(waitErr error) int {
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// cappedBuf accumulates process output up to MAX_CAPTURED_OUTPUT bytes — a
// hostile remote cannot make the importer buffer unbounded stderr. Writes
// past the cap are counted as consumed and dropped (Node's slice()).
type cappedBuf struct {
	mu sync.Mutex
	b  []byte
}

func (w *cappedBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if room := maxCapturedOutput - len(w.b); room > 0 {
		if len(p) > room {
			w.b = append(w.b, p[:room]...)
		} else {
			w.b = append(w.b, p...)
		}
	}
	return len(p), nil
}

func (w *cappedBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.b)
}

// RemoveClone recursively removes a directory returned by CloneCourseRepo.
// Safe to call even if the directory is already gone — a cleanup path must
// not fail because something already cleaned it.
func RemoveClone(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("failed to remove clone directory %s: %w", dir, err)
	}
	return nil
}

// DirectorySizeBytes is the port of `du -sb`: total bytes under dir (the .git
// object store included — that is what a hostile repo actually costs us).
// Symlinks are never followed; their own size counts.
func DirectorySizeBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err // propagated: the caller treats a failed measurement as "retry later" or fatal at the final check
		}
		if d.Type()&os.ModeSymlink != 0 {
			info, lerr := os.Lstat(path)
			if lerr == nil {
				total += info.Size()
			}
			return nil
		}
		if !d.IsDir() {
			info, ierr := d.Info()
			if ierr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("failed to measure %s: %w", dir, err)
	}
	return total, nil
}

func derefInt64(v *int64, fallback int64) int64 {
	if v == nil {
		return fallback
	}
	return *v
}

func derefString(v *string, fallback string) string {
	if v == nil {
		return fallback
	}
	return *v
}
