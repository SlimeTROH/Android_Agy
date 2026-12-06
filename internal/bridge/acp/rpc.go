package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
)

type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (err *rpcError) Error() string {
	return fmt.Sprintf("ACP error %d: %s", err.Code, err.Message)
}

type rpcClient struct {
	stdin        io.WriteCloser
	stdout       io.Reader
	process      *childProcess
	onFrame      func(*rpcClient, rpcMessage)
	done         chan struct{}
	promptImages bool

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]chan rpcMessage
	nextID  uint64
	err     error
}

func startRPC(cmd *exec.Cmd, onFrame func(*rpcClient, rpcMessage)) (*rpcClient, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	process, err := startChild(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	client := &rpcClient{
		stdin: stdin, stdout: stdout, process: process, onFrame: onFrame,
		done: make(chan struct{}), pending: make(map[string]chan rpcMessage),
	}
	go client.readLoop()
	return client, nil
}

func (c *rpcClient) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *rpcClient) call(ctx context.Context, method string, params any, result any) error {
	return c.callStarted(ctx, method, params, result, nil)
}

func (c *rpcClient) callStarted(ctx context.Context, method string, params any, result any, started func(error)) error {
	if err := ctx.Err(); err != nil {
		if started != nil {
			started(err)
		}
		return err
	}
	c.mu.Lock()
	c.nextID++
	id := strconv.FormatUint(c.nextID, 10)
	reply := make(chan rpcMessage, 1)
	c.pending[id] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	err := c.write(rpcMessage{ID: json.RawMessage(id), Method: method, Params: mustJSON(params)})
	if started != nil {
		started(err)
	}
	if err != nil {
		return err
	}
	select {
	case response := <-reply:
		if response.Error != nil {
			return response.Error
		}
		if result != nil {
			if err := json.Unmarshal(response.Result, result); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	}
}

func (c *rpcClient) notify(method string, params any) error {
	return c.write(rpcMessage{Method: method, Params: mustJSON(params)})
}

func (c *rpcClient) respond(id json.RawMessage, result any) error {
	return c.write(rpcMessage{ID: id, Result: mustJSON(result)})
}

func (c *rpcClient) reject(id json.RawMessage, code int, message string) error {
	return c.write(rpcMessage{ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (c *rpcClient) write(message rpcMessage) error {
	message.Version = "2.0"
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !c.alive() {
		return fmt.Errorf("%w: ACP process exited", ErrUnavailable)
	}
	if err := json.NewEncoder(c.stdin).Encode(message); err != nil {
		return fmt.Errorf("%w: write ACP frame: %v", ErrUnavailable, err)
	}
	return nil
}

func (c *rpcClient) close() {
	c.stdin.Close()
	c.process.terminate()
	<-c.done
}

func (c *rpcClient) readLoop() {
	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)
	var readErr error
	for scanner.Scan() {
		line := bytes.TrimSpace(bytes.TrimPrefix(scanner.Bytes(), []byte{0xef, 0xbb, 0xbf}))
		if len(line) == 0 {
			continue
		}
		var frame rpcMessage
		if err := json.Unmarshal(line, &frame); err != nil {
			readErr = fmt.Errorf("invalid JSON-RPC frame: %w", err)
			break
		}
		if frame.Version != "2.0" {
			readErr = fmt.Errorf("unexpected JSON-RPC version %q", frame.Version)
			break
		}
		if frame.Method != "" {
			c.onFrame(c, frame)
			continue
		}
		c.mu.Lock()
		reply := c.pending[string(frame.ID)]
		delete(c.pending, string(frame.ID))
		c.mu.Unlock()
		if reply != nil {
			reply <- frame
		}
	}
	c.stdin.Close()
	c.process.terminate()
	waitErr := c.process.cmd.Wait()
	c.mu.Lock()
	c.err = fmt.Errorf("%w: %w", ErrUnavailable, errors.Join(readErr, scanner.Err(), waitErr, io.EOF))
	c.mu.Unlock()
	close(c.done)
}

func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}
