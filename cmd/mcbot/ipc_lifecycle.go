package main

const ipcMaxGenerationIDs = 4096

// 拨号前持有会话代次锁。旧客户端沿用进程序号，切换观察模式时也不能复用旧连接的代次。
// 长期运行时限制历史标识占用。超出预算的标识始终使用进程序号，避免淘汰后从 1 重新计数。
func (s *ipcSession) connectionGeneration(id string, serial uint64, observe bool) uint64 {
	if len(id) > ipcMaxSubscriptionIDBytes {
		return serial
	}
	if s.generations == nil {
		s.generations = make(map[string]uint64)
	}
	last, tracked := s.generations[id]
	if !tracked && len(s.generations) >= ipcMaxGenerationIDs {
		return serial
	}
	if observe {
		serial = last + 1
	}
	s.generations[id] = serial
	return serial
}

// 只有显式请求事件的连接才需要转发。网络回调只唤醒发送端，积压时按权威计数补齐每轮，
// 不在收包循环里等待 stdout。Run 结束后最后读取一次计数，保证断线终态不越过出生事件。
func (x *ipcBot) runConnection(ev *ipcEvent) error {
	if ev.Sequence == 0 {
		return x.b.Run()
	}
	wake := make(chan struct{}, 1)
	x.b.OnSpawnRound = func(int64) { signalIPC(wake) }
	ended := make(chan error, 1)
	go func() { ended <- x.b.Run() }()

	var sent int64
	for {
		var err error
		var done bool
		select {
		case <-wake:
		case err = <-ended:
			done = true
		}
		for latest := x.b.SpawnEventSeq(); sent < latest; {
			sent++
			name := "spawned"
			if sent > 1 {
				name = "respawned"
			}
			ev.Sequence++
			x.process.emit(ipcEvent{Event: name, ID: ev.ID, Generation: ev.Generation,
				GameProtocol: ev.GameProtocol, Sequence: ev.Sequence, SpawnRound: uint64(sent), Reason: x.transitionReason(sent)})
			if sent == 1 && x.spawnReady != nil {
				close(x.spawnReady)
			}
		}
		if done {
			return err
		}
	}
}
