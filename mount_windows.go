//go:build windows

package main

import (
	"fmt"
	"os"
	"os/signal"

	"github.com/winfsp/go-winfsp"
	"github.com/winfsp/go-winfsp/gofs"
)

// volumePrefix (-volprefix, e.g. `\wal\z`): the volume mounted as a network drive
// (`\\wal\z`, its files addressable by that UNC path) instead of a local disk.
var volumePrefix string

// fileInfoTimeout (-fileinfotimeout, ms): how long Windows caches file information,
// infinite by default: the image never changes and every write of the overlay goes
// through the mount, so Windows' cache stays right. With a finite timeout (even 1 s)
// the cache manager sent every read to the file system: 50 us per read instead of a
// few, and a game reading its archives in 3000-byte pieces (Gouketsuji Ichizoku, Type
// X2) loaded for minutes.
var fileInfoTimeout uint = 0xFFFFFFFF

// Mount mounts the overlay filesystem at the given Windows drive letter (e.g. "Z:").
// This call blocks until the process receives an interrupt signal or is killed.
func Mount(sq *SquashLayer, upperDir string, drive string, debug bool) error {
	overlayFS := &OverlayFileSystem{
		squash:   sq,
		upperDir: upperDir,
		debug:    debug,
	}

	if debug {
		fmt.Fprintf(os.Stderr, "Mounting with go-winfsp at %s ...\n", drive)
	}

	// the kernel's cache on (1 s, WinFsp's samples' value): games reading their files in small
	// pieces (Chase H.Q. 2's models, 4 MB each: ~2 s apiece with every read sent here)
	opts := []winfsp.Option{winfsp.FileInfoTimeout(uint32(fileInfoTimeout))}
	if volumePrefix != "" {
		opts = append(opts, winfsp.VolumePrefix(volumePrefix))
	}
	ptfs, err := winfsp.Mount(
		gofs.New(overlayFS),
		drive,
		opts...,
	)
	if err != nil {
		return fmt.Errorf("WinFsp mount failed for %s: %w", drive, err)
	}
	defer ptfs.Unmount()

	if debug {
		fmt.Fprintf(os.Stderr, "Mounted successfully. Waiting for interrupt...\n")
	}

	// Block until the process is killed or interrupted.
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	<-ch

	if debug {
		fmt.Fprintf(os.Stderr, "Unmounting...\n")
	}
	return nil
}

// Umount is a no-op on the go-winfsp path; the mount is cleaned up
// when the process exits. Provided for CLI interface compatibility.
func Umount(drive string) error {
	return nil
}
