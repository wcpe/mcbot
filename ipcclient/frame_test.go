package ipcclient

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestFrameBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int
		scan  func(io.Reader) *bufio.Scanner
	}{{"command", MaxCommandBytes, NewCommandScanner}, {"event", MaxEventBytes, NewEventScanner}} {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range []int{65535, 65536, 65537, tc.limit - 1, tc.limit, tc.limit + 1} {
				line := "雪" + strings.Repeat("x", n-len("雪"))
				for _, end := range []string{"\n", "\r\n", ""} {
					s := tc.scan(strings.NewReader(line + end))
					if n > tc.limit {
						if s.Scan() || !errors.Is(s.Err(), ErrFrameTooLarge) {
							t.Fatalf("未拒绝 %d 字节，行尾 %q，错误 %v", n, end, s.Err())
						}
					} else if !s.Scan() || s.Text() != line || s.Scan() || s.Err() != nil {
						t.Fatalf("未完整读取 %d 字节，行尾 %q，错误 %v", n, end, s.Err())
					}
				}
			}
		})
	}
}

func TestFragmentedFrames(t *testing.T) {
	// 一次只读一个字节，覆盖扩容、跨读取的 CRLF、空行、下一帧及无行尾的 EOF。
	line := strings.Repeat("x", 65537)
	s := NewEventScanner(iotest.OneByteReader(strings.NewReader(line + "\r\n\nend\nlast\r")))
	for _, want := range []string{line, "", "end", "last\r"} {
		if !s.Scan() || s.Text() != want {
			t.Fatalf("分段读取后帧不完整，期望 %d 字节，实际 %d，错误 %v", len(want), len(s.Bytes()), s.Err())
		}
	}
	if s.Scan() || s.Err() != nil {
		t.Fatalf("额外帧或错误 %v", s.Err())
	}
	// 末尾只有 CR 而没有 LF 时，CR 仍是帧的一部分。
	s = NewCommandScanner(strings.NewReader(strings.Repeat("x", MaxCommandBytes) + "\r"))
	if s.Scan() || !errors.Is(s.Err(), ErrFrameTooLarge) {
		t.Fatalf("未计算末尾单独的 CR，错误 %v", s.Err())
	}
}

func TestEventBudgetRecovery(t *testing.T) {
	c := &Client{events: make(chan Event, MaxBufferedEvents), closing: make(chan struct{})}
	var b eventBudget
	// 多次绕过环形数组末尾，检查 FIFO 按各帧实际长度归还空间。
	for i := range 2 * MaxBufferedEvents {
		size := 1 + i%7
		if err := b.deliver(c, Event{Event: "small"}, size); err != nil {
			t.Fatal(err)
		}
		if !b.fits(len(c.events), 0) || b.bytes != size || b.count != 1 {
			t.Fatalf("第 %d 次发送后字节 %d，条数 %d", i, b.bytes, b.count)
		}
		<-c.events
	}
	for range MaxBufferedEventBytes / MaxEventBytes {
		if err := b.deliver(c, Event{Event: "large"}, MaxEventBytes); err != nil {
			t.Fatal(err)
		}
	}
	if b.fits(len(c.events), 1) {
		t.Fatal("已达字节上限仍可入队")
	}
	sent := make(chan error, 1)
	go func() { sent <- b.deliver(c, Event{Event: "last"}, MaxEventBytes) }()
	select {
	case err := <-sent:
		t.Fatalf("未等到消费就返回 %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	<-c.events
	select {
	case err := <-sent:
		if err != nil || b.bytes != MaxBufferedEventBytes {
			t.Fatalf("消费恢复后入队失败 %v，字节 %d", err, b.bytes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("释放空间后交付未恢复")
	}
	for len(c.events) > 1 {
		if (<-c.events).Event != "large" {
			t.Fatal("恢复读取后队列顺序错误")
		}
	}
	if (<-c.events).Event != "last" || !b.fits(0, MaxEventBytes) || b.count != 0 || b.bytes != 0 {
		t.Fatal("最后一帧未交付或预算未回收")
	}
}

// JSON 对 []byte 采用标准 Base64。先量空信封，再计算边界，不能用二进制长度直接套帧上限。
func TestBinaryEnvelopeBudget(t *testing.T) {
	type envelope struct {
		Data []byte `json:"data"`
	}
	empty, _ := json.Marshal(envelope{[]byte{}})
	for _, limit := range []int{MaxCommandBytes, MaxEventBytes} {
		n := 3 * ((limit - len(empty)) / 4)
		for _, raw := range []int{n - 1, n, n + 1} {
			data := bytes.Repeat([]byte{0xff}, raw)
			frame, err := json.Marshal(envelope{data})
			if err != nil || len(frame) != len(empty)+base64.StdEncoding.EncodedLen(raw) || (len(frame) > limit) != (raw > n) {
				t.Fatalf("原始 %d 字节编码后 %d，预算 %d，错误 %v", raw, len(frame), limit, err)
			}
			if raw == n {
				var decoded envelope
				if json.Unmarshal(frame, &decoded) != nil || !bytes.Equal(data, decoded.Data) {
					t.Fatal("边界二进制未无损还原")
				}
			}
		}
	}
}

func TestClientCommandLimit(t *testing.T) {
	c, err := Spawn(buildClientBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Negotiate("hello", 1); err != nil {
		t.Fatal(err)
	}
	read := func(name string) Event {
		t.Helper()
		select {
		case ev, ok := <-c.Events():
			if !ok || ev.Event != name {
				t.Fatalf("等待 %s 得到 %s，通道可读 %v", name, ev.Event, ok)
			}
			return ev
		case <-time.After(6 * time.Second):
			t.Fatalf("等待 %s 超时", name)
			return Event{}
		}
	}
	read("ready")
	read("negotiated")
	for _, n := range []int{65535, 65536, 65537, MaxCommandBytes - 1, MaxCommandBytes, MaxCommandBytes + 1} {
		cm := Command{Cmd: "ping", RequestID: "雪"}
		header, _ := json.Marshal(cm)
		cm.RequestID += strings.Repeat("x", n-len(header))
		err = c.SendCommand(cm)
		if n > MaxCommandBytes {
			if !errors.Is(err, ErrFrameTooLarge) {
				t.Fatalf("超长命令错误 %v", err)
			}
		} else if err != nil || read("pong").RequestID != cm.RequestID {
			t.Fatalf("%d 字节的探测请求被截断或失败 %v", n, err)
		}
	}
	if !errors.Is(c.Send(map[string]any{"cmd": "ping", "request_id": strings.Repeat("雪", MaxCommandBytes/3)}), ErrFrameTooLarge) {
		t.Fatal("旧入口未按 UTF-8 字节数拒绝大帧")
	}
	if err = c.SendCommand(Command{Cmd: "capabilities", RequestID: "after", GameProtocol: 763}); err != nil {
		t.Fatal(err)
	}
	if ev := read("capabilities"); ev.RequestID != "after" || ev.Capabilities == nil || ev.Capabilities.GameProtocol != 763 {
		t.Fatal("超限命令污染了后续能力查询")
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	read("exiting")
}

// 使用独立写端构造合法最大事件、坏帧和不读事件的情形，不依赖 mcbot 的输出编码器。
func TestEventSource(t *testing.T) {
	mode := os.Getenv("MCBOT_TEST_EVENT_SOURCE")
	if mode == "" {
		return
	}
	const prefix = `{"event":"source","reason":"`
	const suffix = `"}`
	write := func(n int) {
		fmt.Fprint(os.Stdout, prefix, strings.Repeat("z", n-len(prefix)-len(suffix)), suffix, "\r\n")
	}
	switch mode {
	case "max":
		write(MaxEventBytes)
	case "large":
		write(MaxEventBytes + 1)
	case "invalid":
		fmt.Fprintln(os.Stdout, `{"event":"bad","id":37}`)
	case "utf8":
		_, _ = os.Stdout.Write([]byte("{\"event\":\"\xff\"}\n"))
	case "full":
		for range MaxBufferedEvents + 1 {
			write(50)
		}
	case "bytes":
		for range MaxBufferedEventBytes/MaxEventBytes + 1 {
			write(MaxEventBytes)
		}
	case "diagnostic":
		fmt.Fprintln(os.Stderr, "output_timeout synthetic-private-detail")
		os.Exit(1)
	default:
		os.Exit(2)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestClientDeliveryFailures(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		want  error
		count int
	}{
		{"max", nil, 1}, {"large", ErrFrameTooLarge, 0}, {"invalid", ErrInvalidEvent, 0}, {"utf8", ErrInvalidEvent, 0},
		{"full", ErrEventQueueFull, MaxBufferedEvents}, {"bytes", ErrEventQueueFull, MaxBufferedEventBytes / MaxEventBytes},
		{"diagnostic", nil, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestEventSource$")
			cmd.Env = append(os.Environ(), "MCBOT_TEST_EVENT_SOURCE="+tc.mode)
			c, err := startClient(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if tc.mode == "max" {
				select {
				case ev := <-c.Events():
					if ev.Event != "source" || len(ev.Reason) != MaxEventBytes-len(`{"event":"source","reason":""}`) {
						t.Fatal("最大事件被截断")
					}
				case <-time.After(6 * time.Second):
					t.Fatal("读取最大事件超时")
				}
				if err = c.Close(); err != nil {
					t.Fatal(err)
				}
				return
			}
			select {
			case <-c.done:
			case <-time.After(9 * time.Second):
				t.Fatal("停止消费或帧错误后子进程未自行回收")
			}
			err = c.Close()
			if tc.mode == "diagnostic" {
				if err == nil || !strings.Contains(err.Error(), "output_timeout") || strings.Contains(err.Error(), "private-detail") {
					t.Fatalf("诊断未正确归类与脱敏 %v", err)
				}
			} else if !errors.Is(err, tc.want) || c.Close() != err {
				t.Fatalf("关闭错误 %v，期望 %v", err, tc.want)
			}
			if len(c.events) != tc.count || cmd.ProcessState == nil || !cmd.ProcessState.Exited() {
				t.Fatalf("未保留已交付的整帧或未回收进程，剩余 %d", len(c.events))
			}
		})
	}
}

func BenchmarkBinaryEventEncoding(b *testing.B) {
	frame := struct {
		Data []byte `json:"data"`
	}{make([]byte, 1<<20)}
	b.ReportAllocs()
	b.SetBytes(int64(len(frame.Data)))
	b.ResetTimer()
	for range b.N {
		data, err := json.Marshal(frame)
		if err != nil || len(data) > MaxEventBytes {
			b.Fatal("事件超过预算")
		}
	}
	b.ReportMetric(float64(base64.StdEncoding.EncodedLen(len(frame.Data))), "base64-B/op")
}
