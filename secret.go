package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const mask = "****"

// remote is a parsed connection URL whose password is kept apart from the URL.
type remote struct {
	u        url.URL
	password string
}

func parseRemoteURL(raw string) (remote, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	// url.Parse errors quote the input, password included, so they are never wrapped.
	if err != nil {
		return remote{}, errors.New("the remote URL could not be parsed (value hidden); percent-encode special characters in the password")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return remote{}, errors.New("the remote URL must start with postgres:// or postgresql:// (value hidden)")
	}
	if u.Hostname() == "" {
		return remote{}, errors.New("the remote URL has no host (value hidden)")
	}
	var r remote
	if u.User != nil {
		r.password, _ = u.User.Password()
		u.User = url.User(u.User.Username())
	}
	q := u.Query()
	if p := q.Get("password"); p != "" {
		r.password = p
		q.Del("password")
	}
	if q.Get("connect_timeout") == "" {
		q.Set("connect_timeout", "15")
	}
	u.RawQuery = q.Encode()
	r.u = *u
	return r, nil
}

// conn is the URL to hand to libpq, without the password (that goes in PGPASSWORD).
func (r remote) conn() string { return r.u.String() }

// via points the URL at the tunnel's local end.
func (r remote) via(host string, port int) string {
	u := r.u
	u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return u.String()
}

func (r remote) user() string {
	if r.u.User == nil {
		return ""
	}
	return r.u.User.Username()
}

func (r remote) dbname() string { return strings.TrimPrefix(r.u.Path, "/") }

// display is the URL as it may be printed.
func (r remote) display() string {
	u := r.u
	u.RawQuery = ""
	s := u.String()
	if r.password != "" && u.User != nil {
		s = strings.Replace(s, "://"+u.User.String()+"@", "://"+u.User.String()+":"+mask+"@", 1)
	}
	return s
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(postgres(?:ql)?://[^:/@\s]*:)[^@\s]+(@)`),
	regexp.MustCompile(`(?i)(password\s*=\s*)(?:'(?:[^'\\]|\\.)*'|[^\s&]+)`),
	regexp.MustCompile(`(?i)(PGPASSWORD=)\S+`),
}

// redactor masks secret values and anything shaped like a password in a connection string.
type redactor struct {
	mu      sync.Mutex
	secrets []string
}

func (r *redactor) add(s string) {
	if s == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	forms := []string{s, url.QueryEscape(s), url.PathEscape(s), strings.TrimPrefix(url.UserPassword("", s).String(), ":")}
	for _, f := range forms {
		dup := false
		for _, have := range r.secrets {
			dup = dup || have == f
		}
		if !dup {
			r.secrets = append(r.secrets, f)
		}
	}
	sort.Slice(r.secrets, func(i, j int) bool { return len(r.secrets[i]) > len(r.secrets[j]) })
}

func (r *redactor) redact(s string) string {
	// Known secrets first: a pattern stops at the first @ and would leave the rest of the password.
	r.mu.Lock()
	for _, sec := range r.secrets {
		s = strings.ReplaceAll(s, sec, mask)
	}
	r.mu.Unlock()
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, "${1}"+mask+"${2}")
	}
	return s
}

// redactWriter redacts whole lines, so a secret split across two writes is still caught.
type redactWriter struct {
	mu  sync.Mutex
	w   io.Writer
	r   *redactor
	buf []byte
}

func newRedactWriter(w io.Writer, r *redactor) *redactWriter { return &redactWriter{w: w, r: r} }

func (w *redactWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		if _, err := io.WriteString(w.w, w.r.redact(string(w.buf[:i+1]))); err != nil {
			return len(p), err
		}
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 64<<10 {
		return len(p), w.flushLocked()
	}
	return len(p), nil
}

func (w *redactWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushLocked()
}

func (w *redactWriter) flushLocked() error {
	if len(w.buf) == 0 {
		return nil
	}
	_, err := io.WriteString(w.w, w.r.redact(string(w.buf)))
	w.buf = nil
	return err
}
