// Command notices writes THIRD_PARTY_NOTICES for one release archive: the
// licence and notice files of every module linked into the Server, of every
// module linked into the Backend binary, and the licence of the Go standard
// library. It fails, and writes nothing, when a module has no licence file.
// Classifying the licences is left to the person who reviews the release.
//
// It starts no process (only internal/runner may). scripts/release.sh runs
// the Go commands and calls it twice:
//
//	notices modules --server FILE --backend BINARY
//	    prints "path@version" of every module of both binaries, one per line.
//	    FILE holds the output of
//	    go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' PKG
//	    run with the GOOS of the Server build.
//
//	notices render --server FILE --backend BINARY --backend-name TEXT --goos OS --goarch ARCH
//	               --downloads FILE --goroot DIR --out FILE
//	    writes the notices. FILE of --downloads holds the output of
//	    go mod download -json for the modules that "modules" printed.
package main

import (
	"debug/buildinfo"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const usage = "usage: notices modules|render [flags]"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "notices: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 || (args[0] != "modules" && args[0] != "render") {
		return fmt.Errorf(usage)
	}
	fs := flag.NewFlagSet("notices "+args[0], flag.ContinueOnError)
	server := fs.String("server", "", "file with the module list of the Server")
	backend := fs.String("backend", "", "installed Backend binary")
	name := fs.String("backend-name", "", "name and tag of the Backend, for the section title")
	goos := fs.String("goos", "", "GOOS of the Server build, for the section title")
	goarch := fs.String("goarch", "", "GOARCH of the Server build, for the section title")
	downloads := fs.String("downloads", "", "file with the output of go mod download -json")
	goroot := fs.String("goroot", "", "GOROOT of the Go toolchain")
	out := fs.String("out", "", "file to write")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *server == "" || *backend == "" {
		return fmt.Errorf(usage)
	}

	list, err := os.ReadFile(*server)
	if err != nil {
		return err
	}
	serverMods, err := ParseModuleList(string(list))
	if err != nil {
		return err
	}
	bi, err := buildinfo.ReadFile(*backend)
	if err != nil {
		return err
	}
	backendMods, err := ModulesFromBuildInfo(bi)
	if err != nil {
		return err
	}

	if args[0] == "modules" {
		seen := map[string]bool{}
		for _, m := range append(serverMods, backendMods...) {
			seen[m.Path+"@"+m.Version] = true
		}
		all := make([]string, 0, len(seen))
		for k := range seen {
			all = append(all, k)
		}
		sort.Strings(all)
		for _, k := range all {
			fmt.Fprintln(stdout, k)
		}
		return nil
	}

	if *name == "" || *goos == "" || *goarch == "" || *downloads == "" || *goroot == "" || *out == "" {
		return fmt.Errorf(usage)
	}
	f, err := os.Open(*downloads)
	if err != nil {
		return err
	}
	defer f.Close()
	fetch, err := ParseDownloads(f)
	if err != nil {
		return err
	}
	goLicense, err := os.ReadFile(filepath.Join(*goroot, "LICENSE"))
	if err != nil {
		return err
	}
	text, err := Render([]Section{
		{Title: "Server: proton-calendar-mcp (" + *goos + "/" + *goarch + ")", Modules: serverMods},
		{Title: "Backend: " + *name, Modules: backendMods},
	}, fetch, string(goLicense))
	if err != nil {
		return err
	}
	return os.WriteFile(*out, []byte(text), 0o644)
}
