package access

import "fmt"

// availableSQL limits badges and degrees (alias %[1]s) to those person $1 can
// get at: an admin's or the instance's own, and those a course they can read
// came with. Anybody can import a repository; what it declares is not
// everybody's business.
const availableSQL = `(%[1]s.repo_id is null or exists (
        select 1 from readable_courses rc join courses cc on cc.id = rc.course_id
         where rc.user_id = $1 and cc.repo_id = %[1]s.repo_id))`

// Available is availableSQL for one alias.
func Available(alias string) string { return fmt.Sprintf(availableSQL, alias) }

// AvailableBadge also needs the course a badge is about.
func AvailableBadge(alias string) string {
	return Available(alias) + ` and (` + alias + `.course_id is null or exists (
        select 1 from readable_courses rc where rc.user_id = $1 and rc.course_id = ` + alias + `.course_id))`
}
