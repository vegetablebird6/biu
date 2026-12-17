package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"
)

const session = "7d483d2c-4e75-472b-b823-cc61df3e4441"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(23)
	}
}

func run() error {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "headless" {
		return runDSH(args[1:])
	}
	if len(args) > 1 && args[0] == "--profile" {
		return runDSH(args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "heartbeat" {
		f, err := os.Create("heartbeat")
		if err != nil {
			return err
		}
		defer f.Close()
		// A finite lifetime keeps a failed cleanup test from leaving a process running.
		for range 400 {
			if _, err := f.WriteString("alive\n"); err != nil {
				return err
			}
			time.Sleep(25 * time.Millisecond)
		}
		return nil
	}
	var request struct {
		Goal string
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		return err
	}
	switch request.Goal {
	case "fenced delivery":
		_, err := fmt.Print("```json\r\n" + `{"summary":"processed fenced delivery","evidence":["validated original reply"]}` + "\r\n```\r\n")
		return err
	case "read only":
		if _, err := os.ReadFile("answer.txt"); err != nil {
			return err
		}
		if err := os.WriteFile("forbidden.txt", []byte("unexpected write"), 0600); err == nil {
			return fmt.Errorf("read-only worker could write to the project")
		}
	case "wait for descendant":
		return exec.Command(os.Args[0], "heartbeat").Run()
	case "fail once":
		f, err := os.OpenFile("attempts.log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString("attempt\n"); err != nil {
			return err
		}
		return fmt.Errorf("intentional worker failure")
	default:
		if err := os.WriteFile("answer.txt", []byte(request.Goal), 0600); err != nil {
			return err
		}
	}
	delivery, err := json.Marshal(map[string]any{
		"summary":  request.Goal,
		"evidence": []string{"answer.txt"},
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "portable worker")
	if output := slices.Index(os.Args, "-o"); output >= 0 {
		if resume := slices.Index(os.Args, "resume"); resume >= 0 && os.Args[resume+1] != session {
			return fmt.Errorf("resume received the wrong session")
		}
		fmt.Printf("{\"type\":\"thread.started\",\"thread_id\":%q}\n", session)
		fmt.Println(`{"type":"turn.completed"}`)
		return os.WriteFile(os.Args[output+1], delivery, 0600)
	}
	_, err = fmt.Println(string(delivery))
	return err
}
