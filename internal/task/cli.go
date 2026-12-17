package task

import (
	"errors"
	"fmt"
	"os"

	"biu/internal/process"
	"biu/internal/worker"
)

const usage = "biu [--wait] run (--readonly|--write) [--resume task-ID] | [--wait] reopen task-ID ROUND [--fresh] | complete task-ID ROUND | status/stop/delete task-ID | web [--no-open] | serve [--origin URL]"

func Run(args []string, routerRules string) error {
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	if len(args) > 0 && args[0] == "__role" {
		return process.RunRoleHelper(args[1:], usage)
	}
	home, err := dataHome()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "router-rules" {
		return writeRouterRules(os.Stdout, home, routerRules)
	}
	if len(args) == 2 && args[0] == "__worker" {
		t, err := findTask(home, args[1])
		if err != nil {
			return err
		}
		return runWorker(t, home, process.WorkerStartupPipe())
	}
	wait := len(args) > 0 && args[0] == "--wait"
	if wait {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "run" {
		var option, source string
		switch {
		case len(args) == 2:
			option = args[1]
		case len(args) == 4 && args[2] == "--resume":
			option, source = args[1], args[3]
		case len(args) == 4 && args[1] == "--resume":
			option, source = args[3], args[2]
		default:
			return errors.New(usage)
		}
		var mode string
		switch option {
		case "--readonly":
			mode = worker.ModeReadonly
		case "--write":
			mode = worker.ModeWrite
		default:
			return errors.New(usage)
		}
		if len(args) == 4 {
			if _, err := taskPath(home, source); err != nil {
				return err
			}
		}
		t, err := start(home, os.Stdin, mode, source)
		if err != nil {
			return err
		}
		fmt.Println(t.id())
		if wait {
			return t.waitForDispatch(1)
		}
		return nil
	}
	if args[0] == "complete" || args[0] == "reopen" {
		fresh := args[0] == "reopen" && len(args) == 4 && args[3] == "--fresh"
		if len(args) != 3 && !fresh || wait && args[0] == "complete" {
			return errors.New(usage)
		}
		round, err := parseRound(args[2])
		if err != nil {
			return err
		}
		if args[0] == "complete" {
			if err := completeTask(home, args[1], round); err != nil {
				return err
			}
			fmt.Println("completed")
			return nil
		}
		t, err := reopenTask(home, args[1], round, fresh, os.Stdin)
		if err != nil {
			return err
		}
		fmt.Println(t.id())
		if wait {
			return t.waitForDispatch(round + 1)
		}
		return nil
	}
	if wait || len(args) != 2 {
		return errors.New(usage)
	}
	switch args[0] {
	case "delete":
		if err := deleteTask(home, args[1]); err != nil {
			return err
		}
		fmt.Println("deleted")
		return nil
	case "status", "stop":
		t, err := taskPath(home, args[1])
		if err != nil {
			return err
		}
		if args[0] == "status" {
			return t.status()
		}
		return t.stop()
	default:
		return errors.New(usage)
	}
}
