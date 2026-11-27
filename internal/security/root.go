package security

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"agentws/internal/ids"
)

// validateRoot checks the shared workspace root: it must not be accessible to
// other users, must be writable by the worker, and new files must be created
// as expected (default ACLs grant the desktop user access).
func (w *Validator) validateRoot(root string, add func(id, title, status, detail string, advisory bool)) {
	fi, err := os.Stat(root)
	if err != nil {
		add("root.exists", "Workspace root exists", "fail", err.Error(), false)
		return
	}
	if fi.Mode().Perm()&0o007 != 0 {
		add("root.private", "Workspace root not accessible to other users", "fail",
			fmt.Sprintf("%s has mode %v; remove access for others (chmod o-rwx)", root, fi.Mode().Perm()), false)
	} else {
		add("root.private", "Workspace root not accessible to other users", "pass", root, false)
	}
	probe := filepath.Join(root, ".aw-write-test-"+ids.New())
	if err := os.WriteFile(probe, []byte("ok"), 0o660); err != nil {
		add("root.writable", "Worker can write the workspace root", "fail", err.Error(), false)
		return
	}
	defer os.Remove(probe)
	pi, _ := os.Stat(probe)
	detail := fmt.Sprintf("new files are created with mode %v", pi.Mode().Perm())
	if st, ok := pi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		detail += fmt.Sprintf(" (unexpected owner uid %d)", st.Uid)
	}
	add("root.writable", "Worker can write the workspace root", "pass", detail, false)
}
