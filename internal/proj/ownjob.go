package proj

import "fmt"

// JobName is the name of the job object that a background watch makes for its children (part 4, 7.2.1).
func JobName(pid int) string {
	return fmt.Sprintf(`Local\sftpx-watch-%d`, pid)
}
