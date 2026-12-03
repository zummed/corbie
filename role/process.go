package role

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// The binary runs one piece of work in a process of its own: a job for a
// runner, a step for a controller. The process is one its starter can stop at
// any moment, and it cannot bring its starter down. It starts with nothing of
// the starter's environment, and the two talk over a channel of their own,
// which nothing it prints can reach.

// Arg, then a name given to Register, makes the binary run one piece of
// work as a process of its own.
const Arg = "run-one-job"

// mains holds what a process of its own runs, by name.
var mains = map[string]func(){}

// Register names what a process of its own runs. A package calls it from
// its init().
func Register(name string, main func()) { mains[name] = main }

// Command gives the command that starts this binary as a process of its
// own that runs what is registered under a name.
func Command(name string) []string {
	exe, _ := os.Executable()
	return []string{exe, Arg, name}
}

// Main runs what the arguments name and exits, when the binary was started
// as a process of its own. Otherwise it returns.
func Main() {
	if len(os.Args) < 2 || os.Args[1] != Arg {
		return
	}
	name := ""
	if len(os.Args) > 2 {
		name = os.Args[2]
	}
	main, ok := mains[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "this binary runs nothing named %q in a process of its own\n", name)
		os.Exit(2)
	}
	main()
	os.Exit(0)
}

// Grace is how long a process that is told to stop is given before it is
// killed, and how long its output is read after it has ended.
const Grace = 2 * time.Second

// A Process is a process started with a channel to it. Nothing but the
// starter holds its ends of the channel.
type Process struct {
	Cmd  *exec.Cmd
	Wire *Wire
	to   *os.File
	from *os.File
}

// Start starts a command in a group of its own, in a directory, with what it
// prints going to out.
func Start(command []string, dir string, out io.Writer) (*Process, error) {
	toChild, toChildW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = toChild.Close() }()
	fromChildR, fromChild, err := os.Pipe()
	if err != nil {
		_ = toChildW.Close()
		return nil, err
	}
	defer func() { _ = fromChild.Close() }()
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = []string{} // nothing of the starter's
	cmd.Dir = dir
	giveChannel(cmd, toChild, fromChild)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = Grace
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = toChildW.Close()
		_ = fromChildR.Close()
		return nil, err
	}
	return &Process{Cmd: cmd, Wire: &Wire{R: fromChildR, W: toChildW}, to: toChildW, from: fromChildR}, nil
}

// Kill stops the process and everything it started.
func (p *Process) Kill() { killGroup(p.Cmd) }

// Ended sees the process and everything it started gone, and what it
// printed read to its end.
func (p *Process) Ended() {
	killGroup(p.Cmd)
	_ = p.Cmd.Wait()
	killGroup(p.Cmd) // once more, for what started at the last moment
}

// Close ends the process and closes the starter's ends of the channel.
func (p *Process) Close() {
	p.Ended()
	_ = p.to.Close()
	_ = p.from.Close()
}

// Open is how a process started by Start begins: it takes its ends of the
// channel, and makes itself a group where the system needs that. Everything
// it starts is in that group, and goes when the group is ended.
func Open() (*Wire, error) {
	from, to := takeChannel()
	if err := startGroup(); err != nil {
		return nil, fmt.Errorf("the process could not make a group of its own: %w", err)
	}
	return &Wire{R: from, W: to}, nil
}

// Lost ends the process, and everything it started with it: its starter has
// gone away, and nothing else would stop them.
func Lost() {
	endGroup()
	os.Exit(3)
}

// WatchOwn calls over once, when what this process holds passes a limit.
func WatchOwn(ctx context.Context, limit int64, over func()) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if int64(m.HeapAlloc) > limit && held() > limit {
				over()
				return
			}
		}
	}
}

// held gives how many bytes of the heap this process holds. The heap's
// size counts what is no longer held and not yet collected, and what the
// process makes while a collection runs, held or not. So one collection
// ends any that is running, and of what the heap has then, a second frees
// what is not held: the rest is held.
func held() int64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	runtime.GC()
	runtime.ReadMemStats(&after)
	// The bytes ever made less the bytes there now are the bytes freed.
	freed := (after.TotalAlloc - after.HeapAlloc) - (before.TotalAlloc - before.HeapAlloc)
	return int64(before.HeapAlloc) - int64(freed)
}
