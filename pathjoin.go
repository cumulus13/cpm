package main

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// Style selects the separator style of the produced path.
type Style int

const (
	StyleNative Style = iota
	StyleLinux
	StyleWindows
)

func isLetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// isAbsAny reports whether p is absolute in either Windows or POSIX syntax,
// independent of the OS cpm runs on.
func isAbsAny(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return h + p[1:]
		}
	}
	return p
}

func cleanSlash(n string) string {
	prefix, rest := "", n
	if len(n) >= 2 && isLetter(n[0]) && n[1] == ':' {
		prefix, rest = n[:2], n[2:]
	}
	unc := prefix == "" && strings.HasPrefix(rest, "//") && !strings.HasPrefix(rest, "///")
	c := ""
	if rest != "" {
		c = path.Clean(rest)
	}
	if unc {
		c = "/" + c
	}
	return prefix + c
}

func joinParts(parts []string) string {
	acc := ""
	for i, p := range parts {
		n := strings.ReplaceAll(p, `\`, "/")
		if i == 0 {
			acc = n
			continue
		}
		n = strings.TrimLeft(n, "/")
		if n == "" {
			continue
		}
		acc = strings.TrimRight(acc, "/") + "/" + n
	}
	return cleanSlash(acc)
}

func (s Style) resolve() Style {
	if s != StyleNative {
		return s
	}
	if runtime.GOOS == "windows" {
		return StyleWindows
	}
	return StyleLinux
}

func render(p string, s Style) string {
	if s.resolve() == StyleWindows {
		return strings.ReplaceAll(p, "/", `\`)
	}
	return p
}

// BuildPath implements cpm's argument rules:
//
//	no args            -> cwd
//	one arg            -> absolute stays; otherwise cwd + arg
//	two or more args   -> first absolute: args joined; first exists in cwd:
//	                      cwd + args; otherwise args joined as given
func BuildPath(cwd string, args []string, style Style) string {
	if len(args) == 0 {
		return render(joinParts([]string{cwd}), style)
	}
	args = append([]string(nil), args...)
	args[0] = expandHome(args[0])
	first := args[0]
	var parts []string
	switch {
	case isAbsAny(first):
		parts = args
	case len(args) == 1:
		parts = append([]string{cwd}, args...)
	default:
		if _, err := os.Lstat(filepath.Join(cwd, first)); err == nil {
			parts = append([]string{cwd}, args...)
		} else {
			parts = args
		}
	}
	return render(joinParts(parts), style)
}
