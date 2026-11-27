package system

import "io/fs"

// owner is not meaningful on Windows; ownership checks only run on Linux
// hosts and guests.
func owner(fs.FileInfo) (uid, gid int) { return -1, -1 }
