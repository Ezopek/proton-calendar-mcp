// Command sessionbackend is a stand-in Backend for Session tests, built from Go
// so it is a real executable on every platform. It is driven by its arguments
// (the command words and the --fake-* flags a test passes), logs what it saw to
// the file named by --fake-log, and never touches the network or any credential.
//
//	--fake-sleep-ms=N   wait N ms before finishing
//	--fake-exit=C       exit status (default 0)
//	--fake-print=TEXT   write TEXT to stdout
//	--fake-flood=N      write N bytes to stdout
//	--fake-log=PATH     append JSON lines: start (pid, args, env, cwd, inherited fd 3, time),
//	                    signal (if one arrives) and exit
//	--fake-wait-file=P  wait (at most 20 s) until P exists
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func logLine(path string, v map[string]any) {
	if path == "" {
		return
	}
	v["pid"], v["t"] = os.Getpid(), time.Now().UnixNano()
	b, _ := json.Marshal(v)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

func main() {
	var logPath, print, waitFile string
	var sleepMS, flood, exit int
	for _, a := range os.Args[1:] {
		k, v, _ := strings.Cut(a, "=")
		switch k {
		case "--fake-log":
			logPath = v
		case "--fake-print":
			print = v
		case "--fake-wait-file":
			waitFile = v
		case "--fake-sleep-ms":
			sleepMS, _ = strconv.Atoi(v)
		case "--fake-flood":
			flood, _ = strconv.Atoi(v)
		case "--fake-exit":
			exit, _ = strconv.Atoi(v)
		}
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for s := range sigs {
			logLine(logPath, map[string]any{"event": "signal", "signal": s.String()})
		}
	}()
	env := os.Environ()
	sort.Strings(env)
	cwd, _ := os.Getwd()
	_, fdErr := os.NewFile(3, "inherited").Stat()
	logLine(logPath, map[string]any{"event": "start", "args": os.Args[1:], "env": env, "cwd": cwd, "fd3": fdErr == nil})

	if waitFile != "" {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(waitFile); err == nil {
				break
			}
		}
	}
	time.Sleep(time.Duration(sleepMS) * time.Millisecond)
	if print != "" {
		fmt.Print(print)
	}
	if flood > 0 {
		fmt.Print(strings.Repeat("x", flood))
	}
	logLine(logPath, map[string]any{"event": "exit", "code": exit})
	os.Exit(exit)
}
