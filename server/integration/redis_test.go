//go:build integration

package integration

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// redisConn is a minimal RESP2 client: enough to scan every key and read
// every value, without adding a Redis library for one test.
type redisConn struct {
	conn net.Conn
	r    *bufio.Reader
}

func dialRedis(t *testing.T, addr string) *redisConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, wait)
	if err != nil {
		t.Fatalf("redis: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	return &redisConn{conn: c, r: bufio.NewReader(c)}
}

func (rc *redisConn) do(t *testing.T, args ...string) any {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := rc.conn.Write([]byte(b.String())); err != nil {
		t.Fatalf("redis write: %v", err)
	}
	v, err := rc.read()
	if err != nil {
		t.Fatalf("redis %s: %v", args[0], err)
	}
	return v
}

func (rc *redisConn) read() (any, error) {
	line, err := rc.r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\r\n")
	if line == "" {
		return nil, fmt.Errorf("empty reply")
	}
	switch line[0] {
	case '+', ':':
		return line[1:], nil
	case '-':
		return nil, fmt.Errorf("redis error: %s", line[1:])
	case '$':
		n, _ := strconv.Atoi(line[1:])
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(rc.r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, _ := strconv.Atoi(line[1:])
		if n < 0 {
			return nil, nil
		}
		out := make([]any, n)
		for i := range out {
			if out[i], err = rc.read(); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown reply %q", line)
}

// dumpAll returns every key and everything stored under it, as text.
func (rc *redisConn) dumpAll(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	cursor := "0"
	for {
		reply := rc.do(t, "SCAN", cursor, "COUNT", "1000").([]any)
		cursor = reply[0].(string)
		for _, k := range reply[1].([]any) {
			key := k.(string)
			fmt.Fprintf(&b, "KEY %s\n", key)
			var v any
			switch rc.do(t, "TYPE", key) {
			case "string":
				v = rc.do(t, "GET", key)
			case "hash":
				v = rc.do(t, "HGETALL", key)
			case "list":
				v = rc.do(t, "LRANGE", key, "0", "-1")
			case "set":
				v = rc.do(t, "SMEMBERS", key)
			case "zset":
				v = rc.do(t, "ZRANGE", key, "0", "-1", "WITHSCORES")
			case "stream":
				v = rc.do(t, "XRANGE", key, "-", "+")
			}
			fmt.Fprintf(&b, "%v\n", v)
		}
		if cursor == "0" {
			return b.String()
		}
	}
}
