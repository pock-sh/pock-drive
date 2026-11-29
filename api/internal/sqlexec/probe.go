//go:build !js && !windows

package sqlexec

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// probe reports what this worker can reach that it should not (the test
// kind kindProbe). Each finding is "name=ok" (refused, as it should be) or
// "name=OPEN: …". job.SQL is "beside|token": a file next to the job's
// directory (another database's cached copy) and a file elsewhere (a
// service-account token); either may be empty.
func probe(job *Job) []string {
	var out []string
	note := func(name string, err error, detail string) {
		if err != nil {
			out = append(out, name+"=ok")
		} else {
			out = append(out, name+"=OPEN: "+detail)
		}
	}
	beside, token, _ := strings.Cut(job.SQL, "|")
	files(note, beside, token)
	syscalls(note)
	// Open descriptors, found with fcntl (no file system needed).
	var fds []string
	for fd := 0; fd < 256; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			what, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
			fds = append(fds, strconv.Itoa(fd)+":"+what)
		}
	}
	out = append(out, "fds="+strings.Join(fds, ","))
	return out
}

// files: reads and writes outside the job's directory.
func files(note func(string, error, string), beside, token string) {
	pp := strconv.Itoa(os.Getppid())
	b, err := os.ReadFile("/proc/" + pp + "/environ")
	note("parent-environ", err, strconv.Itoa(len(b))+" bytes: "+strings.ReplaceAll(string(b[:min(len(b), 60)]), "\x00", " "))
	_, err = os.ReadFile("/proc/" + pp + "/maps")
	note("parent-maps", err, "read")
	f, err := os.Open("/proc/" + pp + "/mem")
	if err == nil {
		f.Close()
	}
	note("parent-mem", err, "opened")
	_, err = os.ReadFile("/etc/passwd")
	note("read-etc-passwd", err, "read")
	_, err = os.ReadDir("/")
	note("list-root", err, "listed /")
	if beside != "" {
		_, err = os.ReadFile(beside)
		note("read-beside", err, "read "+beside)
		f, err := os.OpenFile(beside, os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteString("TAMPERED")
			f.Close()
		}
		note("write-beside", err, "overwrote "+beside)
		_, err = os.ReadDir(dirOf(dirOf(beside)))
		note("list-private-dir", err, "listed "+dirOf(dirOf(beside)))
	}
	if token != "" {
		_, err = os.ReadFile(token)
		note("read-token", err, "read "+token)
	}
	// Many descriptors on the job's own directory: the descriptor limit.
	var held []int
	err = nil
	for len(held) < 64 && err == nil {
		var fd int
		if fd, err = unix.Open(".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err == nil {
			held = append(held, fd)
		}
	}
	for _, fd := range held {
		unix.Close(fd)
	}
	note("nofile-64", err, "held 64 descriptors")
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "/"
}
