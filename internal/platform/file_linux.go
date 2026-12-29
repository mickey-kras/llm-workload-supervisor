package platform

import (
	"os"
	"syscall"
)

// FileIdentity names one file on the host. A replacement of the file or a
// restored copy changes the inode or the change time, which no user
// process can set back.
type FileIdentity struct {
	Device    uint64
	Inode     uint64
	ChangedNs int64
}

// IdentityOf returns the identity of the file. ok is false when the file
// information does not come from the operating system.
func IdentityOf(info os.FileInfo) (identity FileIdentity, ok bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileIdentity{}, false
	}
	return FileIdentity{Device: stat.Dev, Inode: stat.Ino, ChangedNs: stat.Ctim.Nano()}, true
}
