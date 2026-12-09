//go:build windows

package main

import "syscall"

func syscallUTF16Ptr(s string) (*uint16, error) { return syscall.UTF16PtrFromString(s) }
