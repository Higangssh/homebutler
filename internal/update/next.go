package update

import (
	"errors"
	"fmt"
)

// advised is an error together with what to do about it.
type advised struct {
	error
	next string
}

func (a *advised) Unwrap() error { return a.error }

func advise(err error, next string, args ...any) error {
	if err == nil {
		return nil
	}
	return &advised{err, fmt.Sprintf(next, args...)}
}

// nextOf is the advice that comes with an error, or fallback.
func nextOf(err error, fallback string) string {
	var a *advised
	if errors.As(err, &a) {
		return a.next
	}
	return fallback
}

// The commands an advice is made of, for this app.

func (e *engine) again() string { return "homebutler update " + e.app }

func (e *engine) composeCommand(args string) string {
	return "docker compose -f " + e.composeFile + " " + args
}

// byHand is the way for an app homebutler cannot put back.
func (e *engine) byHand() string {
	return fmt.Sprintf("To update it without a way back, make a backup, then run %s and %s", e.composeCommand("pull"), e.composeCommand("up -d"))
}

// getItWorking is for an app that has to work before anything else.
func (e *engine) getItWorking(container string) string {
	return fmt.Sprintf("See why with homebutler docker logs %s, get it working, then run %s", container, e.again())
}
