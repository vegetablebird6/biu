package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func runDSH(args []string) error {
	if len(args) < 6 || args[0] != "--permission-mode" || !slices.Contains(args, "--json") || args[len(args)-1] != "-" {
		return fmt.Errorf("unexpected DSH headless arguments: %v", args)
	}
	const sessionID = "session-7d483d2c-4e75-472b-b823-cc61df3e4441"
	const otherSessionID = "session-1a944127-6b0d-414c-b5ed-f6d29dcbeb7a"
	resume := slices.Index(args, "--session-id")
	if resume >= 0 && (resume+1 >= len(args) || args[resume+1] != sessionID) {
		return fmt.Errorf("DSH received the wrong session ID")
	}
	var request struct{ Goal, Feedback string }
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		return err
	}
	if args[1] == "read-only" {
		if _, err := os.ReadFile("answer.txt"); err != nil {
			return err
		}
		home := os.Getenv("DSH_HOME")
		config, err := os.ReadFile(filepath.Join(home, "config.json"))
		if err != nil {
			return err
		}
		state := filepath.Join(home, "session.state")
		if resume >= 0 {
			if data, err := os.ReadFile(state); err != nil || !strings.HasPrefix(string(data), sessionID+"\n") {
				return fmt.Errorf("DSH resume cannot read its previous state: %q (%v)", data, err)
			}
		}
		if err := os.WriteFile(state, append([]byte(sessionID+"\n"), config...), 0600); err != nil {
			return err
		}
	} else if err := os.WriteFile("answer.txt", []byte(request.Goal), 0600); err != nil {
		return err
	}

	reportedSession := sessionID
	if request.Feedback == "report a different resumed session" {
		reportedSession = otherSessionID
	}
	fmt.Printf("{\"type\":\"session\",\"sessionId\":%q}\n", reportedSession)
	switch {
	case request.Feedback != "":
		fmt.Println(`{"type":"status","phase":"step_end","usage":{"inputTokens":5,"outputTokens":6,"cacheReadTokens":2,"cacheWriteTokens":1,"reasoningTokens":2}}`)
	case resume >= 0:
		fmt.Println(`{"type":"status","phase":"step_end","usage":{"inputTokens":23,"outputTokens":8,"cacheReadTokens":7,"cacheWriteTokens":3,"reasoningTokens":4}}`)
	default:
		fmt.Println(`{"type":"status","phase":"step_end","usage":{"inputTokens":11,"outputTokens":3,"cacheReadTokens":5,"cacheWriteTokens":2,"reasoningTokens":1}}`)
		fmt.Println(`{"type":"status","phase":"step_end","usage":{"inputTokens":17,"outputTokens":4,"cacheReadTokens":6,"cacheWriteTokens":3,"reasoningTokens":2}}`)
	}
	finalSession, reason, summary := reportedSession, "completed", request.Goal
	switch request.Feedback {
	case "emit a conflicting session ID":
		finalSession = otherSessionID
	case "report provider failure":
		reason = "error"
	}
	if request.Feedback != "" {
		summary = request.Feedback
	}
	delivery, err := json.Marshal(map[string]any{
		"summary":  summary,
		"evidence": []string{"checked answer.txt"},
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"type": "final", "sessionId": finalSession,
		"reason": map[string]string{"kind": reason}, "text": string(delivery),
	})
}
