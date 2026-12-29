package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
)

// A write that fails part way (a full disk; here a file size limit) leaves no
// file behind to block the next try.
func TestCreateInDirRemovesHalfAFile(t *testing.T) {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	dir := t.TempDir()
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	err := createInDir(dir, "a.st", []byte("more than four bytes"))
	if rerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); rerr != nil {
		t.Fatal(rerr)
	}
	if err == nil {
		t.Fatal("the write was not limited")
	}
	if _, err := os.Lstat(filepath.Join(dir, "a.st")); !os.IsNotExist(err) {
		t.Errorf("half a file is left: %v", err)
	}
}
