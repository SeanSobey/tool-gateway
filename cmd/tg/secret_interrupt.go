package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
)

// The hooks guardEcho uses; a test replaces them.
var (
	notifyInterrupt = func(c chan<- os.Signal) { signal.Notify(c, os.Interrupt) }
	stopInterrupt   = func(c chan<- os.Signal) { signal.Stop(c) }
	exitInterrupted = func() { os.Exit(130) }
)

// guardEcho keeps a terminal whose echo is off from staying that way: an
// interrupt (Ctrl-C: SIGINT, or CTRL_C_EVENT on Windows) while a secret is
// typed restores the terminal, ends the line on w and exits 130. The
// returned function ends the guard and restores the terminal, once, when
// the read is over. Nothing else changes: without an interrupt the read
// behaves as before.
func guardEcho(restore func(), w io.Writer) func() {
	sig := make(chan os.Signal, 1)
	notifyInterrupt(sig)
	var once sync.Once
	put := func() { once.Do(restore) }
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-sig:
			put()
			fmt.Fprintln(w)
			exitInterrupted()
		case <-done:
		}
	}()
	return func() {
		stopInterrupt(sig)
		close(done)
		<-finished
		put()
	}
}
