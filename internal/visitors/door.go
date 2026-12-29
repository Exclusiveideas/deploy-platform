package visitors

import (
	"context"
	"errors"
	"net"
	"os"
	"time"
)

// door is how a visitor's request gets into a box that has no network. The box
// calls us and waits. When a request arrives, we answer one of those calls.
type door struct {
	listen net.Listener
	calls  chan net.Conn
}

func openDoor(path string) (*door, error) {
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // the box runs as another user
		return nil, errors.Join(err, l.Close())
	}
	d := &door{listen: l, calls: make(chan net.Conn, 32)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			select {
			case d.calls <- c:
			default: // more than an honest app would make
				_ = c.Close()
			}
		}
	}()
	return d, nil
}

// dial takes one of the waiting calls.
func (d *door) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case c := <-d.calls:
		return c, nil
	case <-ctx.Done():
		return nil, errors.New("the app didn't come to the door")
	}
}

// hangUp drops the calls of a box that has stopped.
func (d *door) hangUp() {
	for {
		select {
		case c := <-d.calls:
			_ = c.Close()
		default:
			return
		}
	}
}

func (d *door) close() {
	_ = d.listen.Close()
	d.hangUp()
}
