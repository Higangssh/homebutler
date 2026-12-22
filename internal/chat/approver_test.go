package chat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// Every way a question can end is one the MCP server has words for, and only
// an approval is not an error.
func TestEveryEndOfAQuestionHasAWordForTheAgent(t *testing.T) {
	until := time.Date(2026, 12, 22, 14, 20, 0, 0, time.UTC)
	for status, want := range map[AskStatus]mcp.NotApproved{
		AskDeclined:         {Status: mcp.ApprovalDeclined, Reason: "why", Until: until},
		AskExpired:          {Status: mcp.ApprovalExpired, Reason: "why", Until: until},
		AskBusy:             {Status: mcp.ApprovalBusy, Reason: "why", Until: until},
		AskUnavailable:      {Status: mcp.ApprovalUnavailable, Reason: "why", Until: until},
		AskWithdrawn:        {Status: mcp.ApprovalUnavailable, Reason: "the client that asked had gone before they answered", Until: until},
		AskRefused:          {Status: mcp.ApprovalUnavailable, Reason: "this call cannot be shown to them whole: why", Until: until},
		AskStatus("future"): {Status: mcp.ApprovalUnavailable, Reason: "why", Until: until},
	} {
		var got *mcp.NotApproved
		if !errors.As(notApproved(&Unapproved{Status: status, Reason: "why", Until: until}), &got) || *got != want {
			t.Errorf("%s: %+v, want %+v", status, got, want)
		}
	}
}

func TestTheAskerAsTheMCPServerSeesIt(t *testing.T) {
	r := newAskRig(t)
	approver := r.asker().ForMCP()
	call := toolCall("docker_restart", "web")
	opened := make(chan time.Time, 1)
	type result struct {
		ap  mcp.Approval
		err error
	}
	ask := func(call mcp.Call) chan result {
		done := make(chan result, 1)
		go func() {
			ap, err := approver.Ask(t.Context(), mcp.ApprovalQuestion{Call: call, Client: "some-agent", RunsOn: "pi (192.0.2.4)",
				Opened: func(until time.Time) { opened <- until }})
			done <- result{ap, err}
		}()
		return done
	}
	done := ask(call)
	m, nonce := r.question(1)
	if until := <-opened; !until.Equal(r.clock.Now().Add(answerWithin)) {
		t.Errorf("open until %s", until)
	}
	if !strings.Contains(m.Text, "Runs on: pi (192.0.2.4)") || !strings.Contains(m.Text, "some-agent") {
		t.Errorf("asked %s", m.Text)
	}
	r.press(m, "approve:"+nonce)
	got := <-done
	if got.err != nil {
		t.Fatal(got.err)
	}
	if back, err := got.ap.Start(); err != nil || !reflect.DeepEqual(back, call) {
		t.Errorf("%+v, %v", back, err)
	}
	var no *mcp.NotApproved
	if _, err := got.ap.Start(); !errors.As(err, &no) || no.Status != mcp.ApprovalUnavailable {
		t.Errorf("a second start: %v", err)
	}
	got.ap.Finished("restarted", nil)
	r.over("It ended: restarted.")

	// A nil *Approval in the interface would not be nil to the server.
	call.Args = map[string]any{"name": "a\u200bb"}
	if got = <-ask(call); got.ap != nil || !errors.As(got.err, &no) || len(opened) != 0 {
		t.Errorf("%+v, %v", got.ap, got.err)
	}
}

// The MCP server and the asker together, over the server's own stdin and
// stdout, with nothing behind them but demo answers.
func TestAnAgentAsksThroughTheMCPServer(t *testing.T) {
	r := newAskRig(t)
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	s := mcp.NewServer(&config.Config{}, "test", true)
	os.Stdin, os.Stdout = stdin, stdout
	if err := s.SetApprover(r.asker().ForMCP(), capability.RiskWrite); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		ended <- s.Run()
		_ = outW.Close()
	}()
	answers := bufio.NewScanner(outR)
	call := func(id int, tool string) {
		t.Helper()
		if _, err := fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":{"name":"web"}}}`+"\n", id, tool); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(want ...string) {
		t.Helper()
		if !answers.Scan() {
			t.Fatal("no answer")
		}
		for _, w := range want {
			if !strings.Contains(answers.Text(), w) {
				t.Errorf("want %s in\n%s", w, answers.Text())
			}
		}
	}

	call(1, "docker_restart")
	m, nonce := r.question(1)
	if !strings.Contains(m.Text, "Demo: nothing real will change.") {
		t.Errorf("asked %s", m.Text)
	}
	r.press(m, "approve:"+nonce)
	answer(`"id":1`, `\"status\":\"restarted\"`, `"dev.homebutler/approval":{"status":"approved"}`)
	waitFor(t, func() bool { return len(r.tg.editedMessages()) == 2 }) // running, and how it ended
	r.over("It ended: restarted.")

	call(2, "docker_stop")
	m, nonce = r.question(2)
	r.press(m, "decline:"+nonce)
	answer(`"id":2`, "the owner declined docker_stop", `"isError":true`, `"dev.homebutler/approval":{"status":"declined"}`)

	call(3, "docker_restart")
	m, _ = r.question(3)
	if !strings.Contains(m.Text, "The same call ran at") {
		t.Errorf("asked %s", m.Text)
	}
	_ = inW.Close()
	answer(`"id":3`, "Not run", "had gone before they answered", `{"status":"unavailable"}`)
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not end")
	}
	r.over("The program that asked has stopped. Nothing was run.")
	if got := r.decisions(); got != "proposed approved proposed declined proposed withdrawn" {
		t.Errorf("on record: %s", got)
	}
}

func TestOpenedIsNotCalledForAQuestionNobodyGot(t *testing.T) {
	r := newAskRig(t)
	r.tg.mu.Lock()
	r.tg.failSends, r.tg.sendStatus = 1, 403
	r.tg.mu.Unlock()
	q := restart("web")
	q.Opened = func(time.Time) { t.Error("called") }
	ask(t, context.Background(), r.asker(), q).not(AskUnavailable, "press Start")
}
