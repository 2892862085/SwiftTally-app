// Package captcha runs the bundled EasyCaptcha library through private pipes.
package captcha

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed easy-captcha-1.6.2.jar
var library []byte

//go:embed CaptchaRenderer.java
var bridge []byte

const DefaultMode = "normal"

func Valid(mode string) bool {
	return mode == DefaultMode || mode == "arithmetic" || mode == "chinese"
}

var (
	ErrFont     = errors.New("Chinese font missing")
	ErrRenderer = errors.New("EasyCaptcha unavailable")
)

// Renderer shares a single JVM across requests. A disabled or idle site needs
// no JVM. Answers only travel over an anonymous pipe, never through argv.
type Renderer struct {
	mu      sync.Mutex
	process *worker
}

type worker struct {
	dir    string
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Reader
	idle   *time.Timer
}

func start() (*worker, error) {
	dir, err := os.MkdirTemp("", "swifttally-captcha-")
	if err != nil {
		return nil, err
	}
	const jar = "easy-captcha-1.6.2.jar"
	const src = "CaptchaRenderer.java"
	if err = os.WriteFile(filepath.Join(dir, jar), library, 0600); err == nil {
		err = os.WriteFile(filepath.Join(dir, src), bridge, 0600)
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	cmd := exec.Command("java", "-Djava.awt.headless=true", "-Xmx64m", "--class-path", jar, src)
	cmd.Dir = dir
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if !strings.HasPrefix(strings.ToUpper(name), "ST_") {
			cmd.Env = append(cmd.Env, pair)
		}
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		input.Close()
		if output != nil {
			output.Close()
		}
		os.RemoveAll(dir)
		return nil, err
	}
	return &worker{dir: dir, cmd: cmd, input: input, output: bufio.NewReader(output)}, nil
}

func (r *Renderer) stop() {
	if w := r.process; w != nil {
		if w.idle != nil {
			w.idle.Stop()
		}
		w.input.Close()
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
		_ = os.RemoveAll(w.dir)
		r.process = nil
	}
}

func (r *Renderer) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop()
}

// Render accepts only known mode identifiers. If the pipe stalls, discard the
// worker so the next request can never consume a previous challenge's answer.
func (r *Renderer) Render(ctx context.Context, mode string) (string, string, error) {
	if !Valid(mode) {
		return "", "", ErrRenderer
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if r.process == nil {
		w, err := start()
		if err != nil {
			return "", "", ErrRenderer
		}
		r.process = w
	}
	w := r.process
	if w.idle != nil {
		w.idle.Stop()
	}
	stop := context.AfterFunc(ctx, func() { _ = w.cmd.Process.Kill() })
	_, err := io.WriteString(w.input, mode+"\n")
	var line string
	if err == nil {
		line, err = w.output.ReadString('\n')
	}
	if !stop() || err != nil {
		r.stop()
		return "", "", ErrRenderer
	}
	var idle *time.Timer
	idle = time.AfterFunc(2*time.Minute, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.process == w && w.idle == idle {
			r.stop()
		}
	})
	w.idle = idle
	line = strings.TrimSpace(line)
	if line == "NO_FONT" {
		return "", "", ErrFont
	}
	answer, png, ok := strings.Cut(line, "\t")
	if !ok || answer == "" || !strings.HasPrefix(png, "iVBORw0KGgo") {
		return "", "", ErrRenderer
	}
	return answer, "data:image/png;base64," + png, nil
}
