// Tear's host protocol, version 4: one JSON object per line.
// https://github.com/anomalyco/tear/blob/dev/web/book/src/content/docs/reference/host-protocol.mdx

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

type request struct {
	ID     uint64          `json:"id"`
	Op     string          `json:"op"`
	Node   string          `json:"node"`
	Nodes  []string        `json:"nodes"`
	Bug    *string         `json:"bug"`
	Action json.RawMessage `json:"action"`
}

type failure struct {
	Name     string `json:"name"`
	Message  string `json:"message"`
	KnownBug bool   `json:"knownBug,omitempty"`
}

type replyError struct {
	Kind    string   `json:"kind"`
	Message string   `json:"message"`
	Failure *failure `json:"failure,omitempty"`
}

// assertion is a failed invariant; its name is the failure's identity.
func assertion(name, msg string) *replyError {
	return &replyError{Kind: "assert", Message: msg, Failure: &failure{Name: name, Message: msg}}
}

func defect(format string, args ...any) *replyError {
	return &replyError{Kind: "defect", Message: fmt.Sprintf(format, args...)}
}

type scheduleLog struct {
	Decisions []any `json:"decisions"`
	Forced    int   `json:"forced"`
}

type reply struct {
	V         int                    `json:"v"`
	ID        uint64                 `json:"id"`
	OK        bool                   `json:"ok"`
	Result    any                    `json:"result,omitempty"`
	Error     *replyError            `json:"error,omitempty"`
	Idle      bool                   `json:"idle"`
	Out       []any                  `json:"out"`
	NextTimer *string                `json:"nextTimerNs"`
	Timers    map[string]*string     `json:"timers"`
	Events    []any                  `json:"events"`
	Done      []any                  `json:"done"`
	Decisions map[string]scheduleLog `json:"decisions"`
	Nodes     []any                  `json:"nodes"`
}

// knownBug is a failure that is a filed finding: tear ends the trial quietly
// and counts it (--masks run fails on it).
func knownBug(name, msg string) *replyError {
	e := assertion(name, msg)
	e.Failure.KnownBug = true
	return e
}

// channel is where tear talks to this process: the two descriptors it names,
// a loopback address, or stdin and stdout.
func channel() (io.Reader, io.Writer, error) {
	if v := os.Getenv("TEAR_CHANNEL_FDS"); v != "" {
		a, b, ok := strings.Cut(v, ",")
		r, err1 := strconv.Atoi(a)
		w, err2 := strconv.Atoi(b)
		if !ok || err1 != nil || err2 != nil {
			return nil, nil, fmt.Errorf("TEAR_CHANNEL_FDS=%q: want two descriptors", v)
		}
		os.Unsetenv("TEAR_CHANNEL_FDS")
		return os.NewFile(uintptr(r), "tear-in"), os.NewFile(uintptr(w), "tear-out"), nil
	}
	if addr := os.Getenv("TEAR_CHANNEL_ADDR"); addr != "" {
		c, err := net.Dial("tcp", addr)
		return c, c, err
	}
	return os.Stdin, os.Stdout, nil
}

// serve answers tear's requests one at a time until it hangs up.
func serve(in io.Reader, out io.Writer, handle func(request) (any, *replyError)) error {
	r := bufio.NewReader(in)
	enc := json.NewEncoder(out) // one line per value
	node := "app"
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var q request
		if err := json.Unmarshal(line, &q); err != nil {
			return fmt.Errorf("bad request: %w", err)
		}
		if q.Op == "open" && len(q.Nodes) == 1 {
			node = q.Nodes[0]
		}
		result, fail := handle(q)
		rep := reply{V: 4, ID: q.ID, OK: fail == nil, Error: fail, Idle: true, Out: []any{},
			Timers: map[string]*string{node: nil}, Events: []any{}, Done: []any{}, Nodes: []any{},
			Decisions: map[string]scheduleLog{"platform": {Decisions: []any{}}, "runtime": {Decisions: []any{}}}}
		if q.Op == "describe" {
			rep.Timers = map[string]*string{}
		}
		if fail == nil {
			rep.Result = result
		}
		if err := enc.Encode(rep); err != nil {
			return err
		}
	}
}
