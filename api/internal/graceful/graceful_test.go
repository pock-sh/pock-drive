package graceful

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// slowBody sends n chunks of 1 KiB, one every gap: a big PUT on a slow link.
func slowBody(n int, gap time.Duration) io.Reader {
	r, w := io.Pipe()
	go func() {
		chunk := make([]byte, 1024)
		for i := 0; i < n; i++ {
			time.Sleep(gap)
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		w.Close()
	}()
	return r
}

func start(t *testing.T, o Options) (*Server, string, context.CancelFunc, chan error) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/put", func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		fmt.Fprint(w, n)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	s := &Server{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, &http.Server{Handler: mux}, l, o) }()
	return s, "http://" + l.Addr().String(), cancel, done
}

// A rolling restart: the stop signal arrives while a slow upload streams
// through. It finishes; during the drain new requests are still served but
// told to reconnect (Connection: close); after it, nothing new is accepted.
func TestStopLetsAnInFlightUploadFinish(t *testing.T) {
	s, base, stop, done := start(t, Options{Drain: 300 * time.Millisecond, Grace: 5 * time.Second})
	type res struct {
		n   int
		err error
	}
	put := make(chan res, 1)
	go func() {
		req, _ := http.NewRequest("PUT", base+"/put", slowBody(20, 50*time.Millisecond)) // ~1 s
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			put <- res{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		n, _ := strconv.Atoi(string(b))
		put <- res{n: n}
	}()
	time.Sleep(200 * time.Millisecond)
	stop()
	time.Sleep(100 * time.Millisecond)
	if !s.Draining() {
		t.Fatal("not draining after the stop signal: readiness would still route here")
	}
	fresh := &http.Client{Transport: &http.Transport{DisableKeepAlives: false}}
	resp, err := fresh.Get(base + "/")
	if err != nil {
		t.Fatalf("a request during the drain was refused: %v", err)
	}
	resp.Body.Close()
	if !resp.Close {
		t.Fatal("a response during the drain kept the connection alive: the client would stay on this replica")
	}
	time.Sleep(500 * time.Millisecond) // past the drain: shut down, the upload still going
	if _, err := (&http.Client{Transport: &http.Transport{}}).Get(base + "/"); err == nil {
		t.Fatal("a new request was accepted after the drain")
	}
	r := <-put
	if r.err != nil || r.n != 20*1024 {
		t.Fatalf("the in-flight upload was cut: %+v", r)
	}
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

// What the grace can't cover is cut, and Serve says so.
func TestStopCutsWhatOutlivesTheGrace(t *testing.T) {
	_, base, stop, done := start(t, Options{Drain: 50 * time.Millisecond, Grace: 200 * time.Millisecond})
	errc := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest("PUT", base+"/put", slowBody(40, 50*time.Millisecond)) // ~2 s
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			defer resp.Body.Close()
			if b, _ := io.ReadAll(resp.Body); string(b) == strconv.Itoa(40*1024) {
				err = errors.New("completed")
			}
		}
		errc <- err
	}()
	time.Sleep(100 * time.Millisecond)
	stop()
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Serve: %v, want DeadlineExceeded", err)
	}
	if err := <-errc; err == nil || err.Error() == "completed" {
		t.Fatalf("an upload longer than the grace was not cut: %v", err)
	}
}
