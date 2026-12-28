package ipcclient

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

const (
	// MaxCommandBytes 是命令 JSON 的 UTF-8 字节上限，不含行尾。
	MaxCommandBytes = 1 << 20
	// MaxEventBytes 为事件预留了二进制数据经 Base64 展开后的空间，不含行尾。
	MaxEventBytes = 2 << 20
)

// ErrFrameTooLarge 表示单行编码后的字节数超过了对应方向的预算。
var ErrFrameTooLarge = errors.New("IPC 帧超过字节上限")

// NewCommandScanner 按普通 IPC 命令上限扫描 LF 或 CRLF 分隔的输入。
func NewCommandScanner(r io.Reader) *bufio.Scanner {
	return frameScanner(r, MaxCommandBytes)
}

// NewEventScanner 为自行管理子进程的调用者提供与 Client 相同的事件分帧规则。
func NewEventScanner(r io.Reader) *bufio.Scanner {
	return frameScanner(r, MaxEventBytes)
}

func frameScanner(r io.Reader, limit int) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	// 必须留出完整的 CRLF。否则恰好达到上限的合法帧会被 Scanner 提前拒绝。
	sc.Buffer(make([]byte, 64<<10), limit+2)
	// Scanner 会反复传回尚未消费的前缀。只查找本次新读的部分，避免小分片反复扫描整帧。
	searched := 0
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data[searched:], '\n'); i >= 0 {
			end := searched + i
			searched = 0
			line := bytes.TrimSuffix(data[:end], []byte{'\r'})
			if len(line) > limit {
				return 0, nil, ErrFrameTooLarge
			}
			return end + 1, line, nil
		}
		// 仅当后面还有可能读到 LF 时，才为末尾的 CR 预留一个字节。
		if len(data) > limit && (atEOF || len(data) != limit+1 || data[limit] != '\r') {
			return 0, nil, ErrFrameTooLarge
		}
		if atEOF && len(data) > 0 {
			searched = 0
			return len(data), data, nil
		}
		searched = len(data)
		return 0, nil, nil
	})
	return sc
}
