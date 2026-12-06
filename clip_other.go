//go:build !windows

package main

import "errors"

func nativeClipboard(string) error { return errors.New("no native clipboard") }
