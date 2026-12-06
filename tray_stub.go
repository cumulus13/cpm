//go:build !tray

package main

import "fmt"

func cmdTray(ui *UI, cfg *Config, args []string) int {
	fmt.Println("this binary was built without tray support; build with: go build -tags tray")
	return 2
}
