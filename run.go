package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type RunResult struct {
	Cmd    string `json:"cmd"`
	Exit   int    `json:"exit"`
	Output string `json:"output"`
	Time   string `json:"time"`
}

func lastRun(root string) (RunResult, bool) {
	var r RunResult
	if readJSON(filepath.Join(batonDir(root), "last_run.json"), &r) != nil {
		return r, false
	}
	return r, true
}

// runAndRecord runs a shell command, streams output, and stores the result
// so the next `pack` can show the AI what happened.
func runAndRecord(root, line string, echo bool) RunResult {
	cmd := shellCmd(line)
	cmd.Dir = root
	var buf bytes.Buffer
	if echo {
		cmd.Stdout = io.MultiWriter(os.Stdout, &buf)
		cmd.Stderr = io.MultiWriter(os.Stderr, &buf)
	} else {
		cmd.Stdout, cmd.Stderr = &buf, &buf
	}
	cmd.Stdin = os.Stdin
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = 127
			buf.WriteString(err.Error())
		}
	}
	out := buf.String()
	if len(out) > 200000 {
		out = out[len(out)-200000:]
	}
	r := RunResult{Cmd: line, Exit: code, Output: out, Time: time.Now().Format(time.RFC3339)}
	_ = writeJSON(filepath.Join(ensureBatonDir(root), "last_run.json"), r)
	return r
}

func cmdRun(args []string) {
	root := projectRoot()
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	line := strings.Join(args, " ")
	if line == "" {
		line = loadConfig(root).TestCmd
	}
	if line == "" {
		die("usage: baton run <command>   (or set test_cmd in .baton/config.json)")
	}
	r := runAndRecord(root, line, true)
	if r.Exit != 0 {
		fmt.Fprintf(os.Stderr, "\n✖ exit %d — next `baton pack` will include this output so the AI can fix it\n", r.Exit)
		os.Exit(r.Exit)
	}
	fmt.Fprintln(os.Stderr, "\n✔ passed")
}
