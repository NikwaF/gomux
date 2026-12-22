package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/NikwaF/gomux/internal/config"
	"github.com/NikwaF/gomux/internal/daemon"
	"github.com/NikwaF/gomux/internal/ipc"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "gomux: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	endpoint := ipc.DefaultEndpoint()

	if len(args) == 0 {
		return daemon.RunNew(endpoint, "")
	}

	switch args[0] {
	case "new", "new-session":
		fs := flag.NewFlagSet("new", flag.ContinueOnError)
		name := fs.String("s", "", "session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return daemon.RunNew(endpoint, *name)

	case "attach", "a", "attach-session":
		fs := flag.NewFlagSet("attach", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return daemon.RunAttach(endpoint, *target)

	case "ls", "list-sessions":
		sessions, err := daemon.ListSessions(endpoint)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			fmt.Println("no active sessions")
			return nil
		}
		for _, s := range sessions {
			created := time.Unix(s.CreatedUnix, 0).Format("Mon Jan 2 15:04:05 2006")
			attached := ""
			if s.Clients > 0 {
				attached = " (attached)"
			}
			fmt.Printf("%s: %d windows (created %s) [%dx%d]%s\n", s.Name, s.Windows, created, s.Width, s.Height, attached)
		}
		return nil

	case "rename-session":
		fs := flag.NewFlagSet("rename-session", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rest := fs.Args()
		if len(rest) != 1 {
			return fmt.Errorf("usage: gomux rename-session [-t <old>] <new>")
		}
		return daemon.RenameSession(endpoint, *target, rest[0])

	case "send-keys":
		fs := flag.NewFlagSet("send-keys", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if len(fs.Args()) == 0 {
			return fmt.Errorf("usage: gomux send-keys [-t <session>] <keys...>")
		}
		return daemon.SendKeys(endpoint, *target, fs.Args())

	case "split-window", "splitw":
		fs := flag.NewFlagSet("split-window", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		horizontal := fs.Bool("h", false, "split side by side (tmux -h)")
		_ = fs.Bool("v", false, "split top and bottom (tmux -v, default)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return daemon.SplitWindow(endpoint, *target, *horizontal)

	case "new-window", "neww":
		fs := flag.NewFlagSet("new-window", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return daemon.NewWindow(endpoint, *target)

	case "kill-session":
		fs := flag.NewFlagSet("kill-session", flag.ContinueOnError)
		target := fs.String("t", "", "target session name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *target == "" {
			return fmt.Errorf("missing required flag: -t <name>")
		}
		return daemon.KillSession(endpoint, *target)

	case "kill-server":
		return daemon.KillServer(endpoint)

	case "source-file", "source":
		if len(args) > 2 {
			return fmt.Errorf("usage: gomux source-file [path]")
		}
		path := ""
		if len(args) == 2 {
			path = args[1]
		}
		return daemon.SourceFile(endpoint, path)

	case "show-options":
		cfg, err := config.Load("")
		if err != nil {
			return err
		}
		fmt.Printf("config:         %s\n", config.DefaultPath())
		fmt.Printf("prefix:         C-%c\n", cfg.PrefixRune)
		fmt.Printf("mouse:          %v\n", cfg.Mouse)
		fmt.Printf("base-index:     %d\n", cfg.BaseIndex)
		fmt.Printf("status:         %v\n", cfg.StatusEnabled)
		fmt.Printf("resize-step:    %d\n", cfg.ResizeStep)
		fmt.Printf("history-limit:  %d\n", cfg.HistoryLimit)
		if cfg.DefaultShell != "" {
			fmt.Printf("default-shell:  %s\n", cfg.DefaultShell)
		}
		return nil

	case "__server":
		fs := flag.NewFlagSet("__server", flag.ContinueOnError)
		ep := fs.String("endpoint", endpoint, "ipc endpoint")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return daemon.RunServer(*ep)

	case "-h", "--help", "help":
		printUsage()
		return nil

	default:
		printUsage()
		return fmt.Errorf("unknown command: %s", args[0])
	}
}

func printUsage() {
	fmt.Print(`gomux — tmux-like native terminal multiplexer in pure Go

Usage:
  gomux [new [-s <name>]]               Create a new session and attach
  gomux attach|a [-t <name>]            Attach to an existing session
  gomux ls                              List active sessions
  gomux rename-session [-t <old>] <new> Rename a session
  gomux send-keys [-t <name>] <keys...> Send keys to a session's active pane
  gomux split-window [-t <name>] [-h|-v] Split active pane (-h side-by-side)
  gomux new-window [-t <name>]          Create a new window in session
  gomux kill-session -t <name>          Kill a specific session
  gomux kill-server                     Stop the background server
  gomux source-file [path]              Hot-reload ~/.gomux.conf (or path) live
  gomux show-options                    Print active ~/.gomux.conf options
`)
}
