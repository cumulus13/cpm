package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildPath(t *testing.T) {
	tmp := t.TempDir()
	os.Mkdir(filepath.Join(tmp, "src"), 0o755)
	cwd := filepath.ToSlash(tmp)
	cases := []struct {
		name  string
		cwd   string
		args  []string
		style Style
		want  string
	}{
		{"none linux", "/home/u/p", nil, StyleLinux, "/home/u/p"},
		{"none windows", "/home/u/p", nil, StyleWindows, `\home\u\p`},
		{"single rel", "/home/u/p", []string{"src"}, StyleLinux, "/home/u/p/src"},
		{"single rel win", "/home/u/p", []string{"src"}, StyleWindows, `\home\u\p\src`},
		{"single abs", "/home/u/p", []string{"/etc"}, StyleLinux, "/etc"},
		{"drive cwd linux", `C:\Users\u`, []string{"a"}, StyleLinux, "C:/Users/u/a"},
		{"drive cwd windows", `C:\Users\u`, []string{`a\b`}, StyleWindows, `C:\Users\u\a\b`},
		{"abs first", "/x", []string{"/etc", "hosts"}, StyleLinux, "/etc/hosts"},
		{"missing first", "/nonexistent-cwd", []string{"foo", "bar"}, StyleLinux, "foo/bar"},
		{"existing first", cwd, []string{"src", "x"}, StyleLinux, cwd + "/src/x"},
		{"unc", "/x", []string{`\\srv\share`, "d"}, StyleWindows, `\\srv\share\d`},
		{"dotdot", "/a/b", []string{"../c"}, StyleLinux, "/a/c"},
		{"root", "/", []string{"etc"}, StyleLinux, "/etc"},
	}
	for _, c := range cases {
		if got := BuildPath(c.cwd, c.args, c.style); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
