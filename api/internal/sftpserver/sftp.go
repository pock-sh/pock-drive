package sftpserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Server exposes Pock Drive over native SSH/SFTP (port 2222 by default) using
// standard Pock Drive personal/mount tokens (`odt_...`) for password auth.
// Works seamlessly with macOS SSHFS (macFUSE / FUSE-T), Rclone SFTP, Cyberduck,
// Transmit, ForkLift, and the `sftp` CLI.
type Server struct {
	S        *core.Service
	Verify   func(ctx context.Context, rawToken string) (core.Actor, error)
	Log      *slog.Logger
	Addr     string
	HostKey  ssh.Signer
	mu       sync.Mutex
	listener net.Listener
	port     int
}

func New(svc *core.Service, verify func(context.Context, string) (core.Actor, error), addr string, log *slog.Logger) (*Server, error) {
	if strings.TrimSpace(addr) == "" {
		addr = ":2222"
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	return &Server{
		S:       svc,
		Verify:  verify,
		Log:     log,
		Addr:    addr,
		HostKey: signer,
	}, nil
}

func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

func (s *Server) Run(ctx context.Context) {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("sftp server disabled (listen failed)", "addr", s.Addr, "err", err)
		}
		return
	}
	s.mu.Lock()
	s.listener = ln
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = tcp.Port
	}
	s.mu.Unlock()

	if s.Log != nil {
		s.Log.Info("sftp server listening", "addr", ln.Addr().String())
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

func (s *Server) handleConn(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	var authedActor core.Actor
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	cfg := &ssh.ServerConfig{
		MaxAuthTries: 5,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			tok := strings.TrimSpace(string(pass))
			if tok == "" {
				time.Sleep(350 * time.Millisecond)
				return nil, errors.New("empty token")
			}
			a, err := s.Verify(ctx, tok)
			if err != nil {
				time.Sleep(350 * time.Millisecond)
				return nil, errors.New("invalid pock drive token")
			}
			authedActor = a
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(s.HostKey)

	sshConn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	_ = raw.SetDeadline(time.Time{})
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only session channels supported")
			continue
		}
		ch, requests, err := newCh.Accept()
		if err != nil {
			continue
		}
		go func(in <-chan *ssh.Request) {
			for req := range in {
				ok := req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp"
				_ = req.Reply(ok, nil)
			}
		}(requests)

		h := &pockFS{s: s.S, a: authedActor}
		srv := sftp.NewRequestServer(ch, sftp.Handlers{
			FileGet:  h,
			FilePut:  h,
			FileCmd:  h,
			FileList: h,
		})
		_ = srv.Serve()
		_ = srv.Close()
	}
}

type pockFS struct {
	s *core.Service
	a core.Actor
}

func (f *pockFS) resolve(ctx context.Context, p string) (*core.Node, error) {
	clean := path.Clean("/" + strings.TrimSpace(p))
	rootID, err := f.s.RootID(ctx)
	if err != nil {
		return nil, err
	}
	cur, err := f.s.LoadOwn(ctx, f.a, rootID)
	if err != nil {
		return nil, err
	}
	if clean == "/" || clean == "." {
		return cur, nil
	}
	for _, seg := range strings.Split(strings.TrimPrefix(clean, "/"), "/") {
		if seg == "" {
			continue
		}
		next, err := f.s.ChildNamed(ctx, f.a, cur.ID, seg)
		if err != nil {
			return nil, os.ErrNotExist
		}
		cur = next
	}
	return cur, nil
}

func (f *pockFS) resolveParent(ctx context.Context, p string) (*core.Node, string, error) {
	clean := path.Clean("/" + strings.TrimSpace(p))
	dir := path.Dir(clean)
	base := path.Base(clean)
	parent, err := f.resolve(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	return parent, base, nil
}

func (f *pockFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	ctx := r.Context()
	n, err := f.resolve(ctx, r.Filepath)
	if err != nil {
		return nil, os.ErrNotExist
	}
	if n.Kind == "folder" {
		return nil, os.ErrInvalid
	}
	c, err := f.s.Download(ctx, f.a, n.ID, "")
	if err != nil {
		return nil, err
	}
	return &blobReaderAt{ctx: ctx, svc: f.s, key: c.Key, size: c.Size}, nil
}

type blobReaderAt struct {
	ctx  context.Context
	svc  *core.Service
	key  string
	size int64
}

func (rr *blobReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= rr.size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if off+want > rr.size {
		want = rr.size - off
	}
	if want <= 0 {
		return 0, io.EOF
	}
	rng := fmt.Sprintf("bytes=%d-%d", off, off+want-1)
	obj, err := rr.svc.Blob.OpenRange(rr.ctx, rr.key, rng)
	if err != nil {
		return 0, err
	}
	defer obj.Body.Close()
	n, err := io.ReadFull(obj.Body, p[:want])
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, io.EOF
	}
	return n, err
}

func (f *pockFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	ctx := r.Context()
	parent, base, err := f.resolveParent(ctx, r.Filepath)
	if err != nil {
		return nil, err
	}
	return &memWriterAt{
		commit: func(data []byte) error {
			_, _, err := f.s.SaveStream(ctx, f.a, core.UploadIn{
				ParentID: parent.ID,
				Name:     base,
				Size:     int64(len(data)),
				Conflict: "overwrite",
			}, bytes.NewReader(data))
			return err
		},
	}, nil
}

type memWriterAt struct {
	mu     sync.Mutex
	buf    []byte
	commit func([]byte) error
}

func (w *memWriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	end := int(off) + len(p)
	if end > len(w.buf) {
		nb := make([]byte, end)
		copy(nb, w.buf)
		w.buf = nb
	}
	copy(w.buf[off:], p)
	return len(p), nil
}

func (w *memWriterAt) Close() error {
	w.mu.Lock()
	data := append([]byte(nil), w.buf...)
	w.mu.Unlock()
	return w.commit(data)
}

func (f *pockFS) Filecmd(r *sftp.Request) error {
	ctx := r.Context()
	switch r.Method {
	case "Mkdir":
		parent, base, err := f.resolveParent(ctx, r.Filepath)
		if err != nil {
			return err
		}
		_, err = f.s.CreateFolder(ctx, f.a, parent.ID, base, "fail")
		return err
	case "Remove", "Rmdir":
		n, err := f.resolve(ctx, r.Filepath)
		if err != nil {
			return os.ErrNotExist
		}
		return f.s.Trash(ctx, f.a, n.ID)
	case "Rename":
		n, err := f.resolve(ctx, r.Filepath)
		if err != nil {
			return os.ErrNotExist
		}
		dstParent, dstName, err := f.resolveParent(ctx, r.Target)
		if err != nil {
			return err
		}
		_, err = f.s.Update(ctx, f.a, n.ID, core.UpdateIn{
			ParentID: &dstParent.ID,
			Name:     &dstName,
		})
		return err
	case "Setstat":
		return nil
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

func (f *pockFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	ctx := r.Context()
	switch r.Method {
	case "Stat":
		n, err := f.resolve(ctx, r.Filepath)
		if err != nil {
			return nil, os.ErrNotExist
		}
		return listerAt{nodeFileInfo{n: n}}, nil
	case "List":
		n, err := f.resolve(ctx, r.Filepath)
		if err != nil {
			return nil, os.ErrNotExist
		}
		if n.Kind != "folder" {
			return listerAt{nodeFileInfo{n: n}}, nil
		}
		var out []os.FileInfo
		// Fast O(N) host-mount streaming path!
		if handled, err := f.s.HostDAVList(ctx, f.a, n.ID, func(ch *core.Node) error {
			out = append(out, nodeFileInfo{n: ch})
			return nil
		}); err != nil {
			return nil, err
		} else if handled {
			return listerAt(out), nil
		}
		cursor := ""
		for {
			p, err := f.s.Children(ctx, f.a, n.ID, core.ListOpts{Sort: "name", Limit: 500, Cursor: cursor})
			if err != nil {
				return nil, err
			}
			for _, ch := range p.Items {
				out = append(out, nodeFileInfo{n: ch})
			}
			if p.NextCursor == nil {
				break
			}
			cursor = *p.NextCursor
		}
		return listerAt(out), nil
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(f []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(f, l[offset:])
	if n < len(f) {
		return n, io.EOF
	}
	return n, nil
}

type nodeFileInfo struct{ n *core.Node }

func (fi nodeFileInfo) Name() string {
	if fi.n.Name == "" {
		return "/"
	}
	return fi.n.Name
}
func (fi nodeFileInfo) Size() int64 {
	if fi.n.Kind == "folder" {
		return 0
	}
	return fi.n.Size
}
func (fi nodeFileInfo) Mode() os.FileMode {
	if fi.n.Kind == "folder" {
		return os.ModeDir | 0o755
	}
	return 0o644
}
func (fi nodeFileInfo) ModTime() time.Time {
	if fi.n.UpdatedAt.IsZero() {
		return time.Now()
	}
	return fi.n.UpdatedAt
}
func (fi nodeFileInfo) IsDir() bool { return fi.n.Kind == "folder" }
func (fi nodeFileInfo) Sys() any    { return nil }

var _ = uuid.Nil
var _ = fmt.Sprint
