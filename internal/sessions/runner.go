package sessions

import (
	"context"
	"io"
	"time"

	"agentws/internal/agents"
	"agentws/internal/docker"
	"agentws/internal/ids"
)

// dockerRunner implements agents.Runner by running processes inside a workspace's agent container.
type dockerRunner struct {
	dk        *docker.Client
	container string
}

type dockerProc struct {
	r       *dockerRunner
	execID  string
	pidFile string
	h       *docker.Hijacked
	stdout  *io.PipeReader
	stderr  *io.PipeReader
	done    chan struct{}
	code    int
	err     error
}

type hijackStdin struct{ h *docker.Hijacked }

func (s hijackStdin) Write(p []byte) (int, error) { return s.h.Write(p) }
func (s hijackStdin) Close() error                { return s.h.CloseWrite() }

func (r *dockerRunner) Start(ctx context.Context, cmd, env []string, workdir string) (agents.Process, error) {
	pidFile := "/tmp/aw-" + ids.New() + ".pid"
	id, err := r.dk.ExecCreate(ctx, r.container, &docker.ExecConfig{Cmd: docker.WithPIDFile(pidFile, cmd), Env: env, WorkingDir: workdir,
		AttachStdin: true, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return nil, err
	}
	h, err := r.dk.ExecStart(ctx, id, false)
	if err != nil {
		return nil, err
	}
	or, ow := io.Pipe()
	er, ew := io.Pipe()
	p := &dockerProc{r: r, execID: id, pidFile: pidFile, h: h, stdout: or, stderr: er, done: make(chan struct{})}
	go func() {
		derr := docker.Demux(h, ow, ew)
		ow.Close()
		ew.Close()
		ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		st, ierr := r.dk.ExecInspect(ictx, id)
		p.code = -1
		if ierr == nil {
			p.code = st.ExitCode
		}
		if derr != nil {
			p.err = derr
		}
		h.Close()
		close(p.done)
	}()
	return p, nil
}

func (p *dockerProc) Stdin() io.WriteCloser { return hijackStdin{p.h} }
func (p *dockerProc) Stdout() io.Reader     { return p.stdout }
func (p *dockerProc) Stderr() io.Reader     { return p.stderr }

func (p *dockerProc) Wait() (int, error) {
	<-p.done
	return p.code, p.err
}

func (p *dockerProc) Kill() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := p.r.dk.KillByPIDFile(ctx, p.r.container, p.pidFile)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		p.h.Close()
	}
	return err
}
