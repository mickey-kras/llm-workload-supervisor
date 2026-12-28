// Package platform holds the operations that differ between operating
// systems: file ownership, lock contention and process signals. Other
// packages call it and do not import an operating system package for
// these operations. The package has a Unix implementation.
package platform
