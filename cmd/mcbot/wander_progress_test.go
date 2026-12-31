package main

import (
	"testing"
	"time"

	"github.com/wcpe/mcbot/bot"
)

func TestWanderProgressDistinguishesRestRespawnAndJitter(t *testing.T) {
	var p wanderProgress
	now := time.Now()
	s := bot.State{X: 1, Z: 2, WorldSeq: 1}
	if p.stalled(now, s, true) {
		t.Fatal("首次决策不应判为停滞")
	}
	for i := 1; i <= 10; i++ {
		s.X = 1 + float64(i%2)*.31
		if p.stalled(now.Add(time.Duration(i)*100*time.Millisecond), s, true) != (i == 10) {
			t.Fatalf("小范围摆动没有按时换向 %d", i)
		}
	}
	if p.stalled(now.Add(3*time.Second), s, false) || p.stalled(now.Add(6*time.Second), s, true) {
		t.Fatal("应排除主动休息")
	}
	s.WorldSeq++
	if p.stalled(now.Add(8*time.Second), s, true) {
		t.Fatal("重生或转服沿用旧位置")
	}
	s.Z += 1.5
	if p.stalled(now.Add(10*time.Second), s, true) {
		t.Fatal("正常移动误判停滞")
	}
}
