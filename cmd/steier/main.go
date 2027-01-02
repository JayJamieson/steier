// SPDX-License-Identifier: MIT

// Command steier plans and applies the infrastructure a steier.js declares.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/JayJamieson/steier/internal/diag"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// cli is one invocation: its streams and the flags every command shares.
type cli struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	interactive    bool

	dir   string
	stage string
	json  bool
	yes   bool

	out    string // plan --out
	plan   string // apply --plan
	check  bool   // refresh --check
	write  bool   // refresh --write
	force  bool   // stage rm --force
	update bool   // lock --update
}

type command struct {
	name    string
	args    string
	summary string
	staged  bool // takes --stage
	run     func(ctx context.Context, c *cli, args []string) int
}

var commands []command

func init() {
	commands = []command{
		{name: "init", summary: "make the directory a steier project with the stage dev", run: cmdInit},
		{name: "reference", summary: "print what a program can say", run: cmdReference},
		{name: "stage", args: "new <name> | ls | rm <name> [--force]", summary: "manage stages", run: cmdStage},
		{name: "lock", args: "[--update]", summary: "pin every remote provider source in steier.lock", run: cmdLock},
		{name: "plan", args: "[--out <file>]", summary: "show what apply would do, and save it", staged: true, run: cmdPlan},
		{name: "apply", args: "[--plan <file>] [--yes]", summary: "make what the program declares exist", staged: true, run: cmdApply},
		{name: "destroy", args: "[--yes]", summary: "delete everything the stage's state holds", staged: true, run: cmdDestroy},
		{name: "refresh", args: "[--check] [--write]", summary: "compare the state with what is live", staged: true, run: cmdRefresh},
		{name: "status", summary: "summarize the state, its outputs and the stacks that read it, and say what to do next", staged: true, run: cmdStatus},
		{name: "schema", args: "[<provider or type>]", summary: "list the program's providers and types, or print one schema", staged: true, run: cmdSchema},
		{name: "secret", args: "set <name>", summary: "store a secret for the stage, read from stdin", staged: true, run: cmdSecret},
		{name: "abort", summary: "ask the run holding the stage lock to stop", staged: true, run: cmdAbort},
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, "steier %s: infrastructure as code on ajar\n\nusage: steier <command> [flags]\n\n", currentVersion())
	for _, c := range commands {
		name := c.name
		if c.args != "" {
			name += " " + c.args
		}
		fmt.Fprintf(w, "  %-42s %s\n", name, c.summary)
	}
	fmt.Fprint(w, `
flags:
  --dir <project>   the project directory (default .)
  --stage <name>    the stage, for commands that use one (default dev)
  --json            print JSON only
  --yes, -y         apply and destroy: do not ask first
  --help, --version

exit codes: 0 done, 1 failed, 2 usage error or drift found by refresh --check,
3 apply stopped past what the saved plan approved.
`)
}

func currentVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	args = commandFirst(args)
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		usage(stdout)
		return 0
	case "-version", "--version", "version":
		fmt.Fprintln(stdout, "steier", currentVersion())
		return 0
	}
	var cmd *command
	for i := range commands {
		if commands[i].name == args[0] {
			cmd = &commands[i]
		}
	}
	if cmd == nil {
		fmt.Fprintf(stderr, "steier: unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
	c := &cli{stdin: stdin, stdout: stdout, stderr: stderr, interactive: isTerminal(stdin)}
	fs := flag.NewFlagSet("steier "+cmd.name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.dir, "dir", ".", "the project directory")
	fs.BoolVar(&c.json, "json", false, "print JSON only")
	if cmd.staged {
		fs.StringVar(&c.stage, "stage", state.DefaultStage, "the stage")
	}
	fs.Usage = func() {}
	rest, err := parseFlags(fs, cmd.name, args[1:], c)
	if err != nil {
		if err == flag.ErrHelp {
			fmt.Fprintf(stdout, "usage: steier %s %s\n\n%s\n\nflags:\n", cmd.name, cmd.args, cmd.summary)
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		fmt.Fprintf(stderr, "steier %s: %v\n", cmd.name, err)
		return 2
	}
	return cmd.run(ctx, c, rest)
}

// parseFlags registers the command's own flags and parses flags that may
// appear before, between or after positional arguments, as in
// `steier stage rm prod --force`.
// commandFirst moves flags given before the command, such as
// steier --dir web plan, to after it.
func commandFirst(args []string) []string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-dir" || a == "--dir" || a == "-stage" || a == "--stage":
			i++
		case strings.HasPrefix(a, "-") && a != "-h" && a != "-help" && a != "--help" && a != "-version" && a != "--version":
		default:
			if i == 0 {
				return args
			}
			return append(append([]string{a}, args[:i]...), args[i+1:]...)
		}
	}
	return args
}

func parseFlags(fs *flag.FlagSet, name string, args []string, c *cli) ([]string, error) {
	switch name {
	case "plan":
		fs.StringVar(&c.out, "out", "", "save the plan to this file")
	case "apply":
		fs.StringVar(&c.plan, "plan", "", "apply only what this saved plan approved")
	case "refresh":
		fs.BoolVar(&c.check, "check", false, "exit 0 clean, 1 a read failed, 2 drift")
		fs.BoolVar(&c.write, "write", false, "record drift in the state so apply repairs it")
	case "stage":
		fs.BoolVar(&c.force, "force", false, "rm: forget the stage's resources without deleting them")
	case "lock":
		fs.BoolVar(&c.update, "update", false, "resolve every remote source again, moving branches to their current commit")
	}
	if name == "apply" || name == "destroy" {
		fs.BoolVar(&c.yes, "yes", false, "do not ask first")
		fs.BoolVar(&c.yes, "y", false, "do not ask first")
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && isTTY(f.Fd())
}

// fail reports err, led by its code when it has one, with its fix under
// it, and returns 1.
func (c *cli) fail(err error) int {
	msg, code := err.Error(), provider.Code(err)
	if code != "" && !strings.Contains(msg, code) {
		msg = code + ": " + msg
	}
	d := diag.FromError(err, diag.Context{Stage: c.stage})
	if c.json {
		out := map[string]any{"error": msg, "diagnostics": []diag.Diagnostic{d}}
		if code != "" {
			out["code"] = code
		}
		writeJSON(c.stdout, out)
		return 1
	}
	fmt.Fprintln(c.stderr, "steier:", strings.TrimRight(msg, "\n"))
	fmt.Fprintln(c.stderr, "  fix:", d.Fix)
	return 1
}

func (c *cli) errorf(format string, args ...any) int {
	msg := fmt.Sprintf(format, args...)
	if c.json {
		writeJSON(c.stdout, map[string]string{"error": msg})
	} else {
		fmt.Fprintln(c.stderr, "steier:", strings.TrimRight(msg, "\n"))
	}
	return 1
}
