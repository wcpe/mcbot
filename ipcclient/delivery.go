package ipcclient

import (
	"errors"
	"time"
)

const (
	// MaxBufferedEvents 保留旧版的事件条数上限。大帧还受总字节数约束。
	MaxBufferedEvents = 256
	// MaxBufferedEventBytes 按尚未取出的 JSON 原文计费，不含行尾。
	MaxBufferedEventBytes = 8 << 20
)

// ErrEventQueueFull 表示消费端未能及时接收全部事件。已交付的队列仍可读，调用 Close 获取错误。
var ErrEventQueueFull = errors.New("IPC 事件队列已满，部分事件未交付")

// ErrInvalidEvent 表示收到非 UTF-8、非事件或字段类型错误的帧。
var ErrInvalidEvent = errors.New("IPC 事件格式无效")

// 只有 readLoop 入队，接收方只能减少通道长度。按 FIFO 回收已取出的帧预算，
// 即使取出发生在检查与发送之间，也只会短暂高估用量。
type eventBudget struct {
	sizes              [MaxBufferedEvents]int
	head, count, bytes int
}

func (b *eventBudget) fits(buffered, n int) bool {
	for b.count > buffered {
		b.bytes -= b.sizes[b.head]
		b.head = (b.head + 1) % len(b.sizes)
		b.count--
	}
	return b.count < len(b.sizes) && b.bytes+n <= MaxBufferedEventBytes
}

func (b *eventBudget) deliver(c *Client, ev Event, n int) error {
	var deadline *time.Timer
	var retry *time.Ticker
	for {
		if b.fits(len(c.events), n) {
			// 单写者已经确认条数和字节数有余量，此处不会等待消费者。
			c.events <- ev
			b.sizes[(b.head+b.count)%len(b.sizes)] = n
			b.count++
			b.bytes += n
			return nil
		}
		if deadline == nil {
			deadline = time.NewTimer(time.Second)
			defer deadline.Stop()
			// Events 返回的是原生通道，取出时没有单独的字节释放信号。只在超预算时重查。
			retry = time.NewTicker(5 * time.Millisecond)
			defer retry.Stop()
		}
		select {
		case <-retry.C:
		case <-c.closing:
			return ErrEventQueueFull
		case <-deadline.C:
			return ErrEventQueueFull
		}
	}
}
