// Command notices writes THIRD_PARTY_NOTICES for one release archive: the
// licence and notice files of every module linked into the Server, of every
// module linked into the Backend binary, and the licence of the Go standard
// library. It fails, and writes nothing, when a module has no licence file.
// Classifying the licences is left to the person who reviews the release.
//
//	notices --goos OS --backend FILE --backend-name TEXT --out FILE [--pkg PKG]
//
// Run it from the repository root. It needs the network (the Go module proxy)
// unless the module cache already holds the modules.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "notices: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("notices", flag.ContinueOnError)
	goos := fs.String("goos", "", "GOOS of the Server build (linux or windows)")
	pkg := fs.String("pkg", "./cmd/proton-calendar-mcp", "Server main package")
	backend := fs.String("backend", "", "installed Backend binary")
	name := fs.String("backend-name", "", "name and tag of the Backend, for the section title")
	out := fs.String("out", "", "file to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *goos == "" || *backend == "" || *name == "" || *out == "" || fs.NArg() != 0 {
		return fmt.Errorf("usage: notices --goos OS --backend FILE --backend-name TEXT --out FILE [--pkg PKG]")
	}

	list, err := command([]string{"GOOS=" + *goos, "GOARCH=amd64", "CGO_ENABLED=0"}, "", "go", "list", "-deps",
		"-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}", *pkg)
	if err != nil {
		return err
	}
	server, err := ParseModuleList(list)
	if err != nil {
		return err
	}
	info, err := command(nil, "", "go", "version", "-m", *backend)
	if err != nil {
		return err
	}
	back, err := ParseBuildInfo(info)
	if err != nil {
		return err
	}
	goroot, err := command(nil, "", "go", "env", "GOROOT")
	if err != nil {
		return err
	}
	goLicense, err := os.ReadFile(filepath.Join(strings.TrimSpace(goroot), "LICENSE"))
	if err != nil {
		return err
	}
	// `go mod download` of a module outside any module context needs a scratch directory.
	scratch, err := os.MkdirTemp("", "notices-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	fetch := func(m Module) (string, error) {
		o, err := command([]string{"GOFLAGS=-mod=mod", "GOWORK=off"}, scratch, "go", "mod", "download", "-json", m.Path+"@"+m.Version)
		if err != nil {
			return "", err
		}
		var r struct{ Dir, Error string }
		if err := json.Unmarshal([]byte(o), &r); err != nil {
			return "", err
		}
		if r.Error != "" || r.Dir == "" {
			return "", fmt.Errorf("cannot download: %s", r.Error)
		}
		return r.Dir, nil
	}
	text, err := Render([]Section{
		{Title: "Server: proton-calendar-mcp (" + *goos + "/amd64)", Modules: server},
		{Title: "Backend: " + *name, Modules: back},
	}, fetch, string(goLicense))
	if err != nil {
		return err
	}
	return os.WriteFile(*out, []byte(text), 0o644)
}

// command runs a program and returns its stdout.
func command(env []string, dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
