package bot

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/session"
	"github.com/wcpe/mcproto/version"
)

func TestEveryImportedMcprotoProtocolHasMcbotLoginProfile(t *testing.T) {
	reg := version.NewRegistry()
	for _, spec := range data.VersionManifest() {
		if spec.Status != data.VersionStable {
			t.Fatalf("协议 %d 未通过稳定准入", spec.Protocol)
		}
		schemaReg, err := reg.Load(spec.Protocol)
		if err != nil {
			t.Fatalf("协议 %d schema 装载失败: %v", spec.Protocol, err)
		}
		if _, err := session.LoginIDsFromRegistry(schemaReg, spec.Protocol); err != nil {
			t.Fatalf("协议 %d 登录包表不完整: %v", spec.Protocol, err)
		}
		profile := session.LoginProfileFor(spec.Protocol)
		if profile.LoginSuccessUUID == session.LoginUUIDNone || profile.LoginStartUUIDRequired && !profile.LoginStartHasUUID {
			t.Fatalf("协议 %d 登录字段矛盾", spec.Protocol)
		}
	}
}

func TestMcbotHandshakeLoginConfigurationKeepaliveEveryStableProtocol(t *testing.T) {
	for _, spec := range data.VersionManifest() {
		if spec.Status != data.VersionStable {
			t.Fatalf("协议 %d 未通过稳定准入", spec.Protocol)
		}
		spec := spec
		t.Run(fmt.Sprint(spec.Protocol), func(t *testing.T) {
			reg := version.NewRegistry()
			server, result := startProtocolHarness(t, reg, spec.Protocol)
			defer server.Close()
			b := &Bot{
				Username: "CompatBot",
				Protocol: spec.Protocol,

				SharedReg: reg,
			}
			if err := b.Connect(server.Addr().String()); err != nil {
				t.Fatalf("协议 %d mcbot 登录失败: %v", spec.Protocol, err)
			}
			defer b.Close()
			runDone := make(chan error, 1)
			go func() { runDone <- b.Run() }()
			// 必须拿到对端实际读完心跳的结果，单独出现 EOF 不能证明验收成功。
			select {
			case err := <-result:
				if err != nil {
					t.Fatalf("协议 %d 对端校验失败: %v", spec.Protocol, err)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("对端未确认心跳")
			}
			select {
			case err := <-runDone:
				if err != nil && err != io.EOF && err != net.ErrClosed {
					t.Fatalf("协议 %d mcbot play 失败: %v", spec.Protocol, err)
				}
			case <-time.After(5 * time.Second):
				b.Close()
				t.Fatal("等待 mcbot keepalive 验收超时")
			}
		})
	}
}

func startProtocolHarness(t *testing.T, reg *version.Registry, protocol int32) (net.Listener, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			result <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		result <- serveProtocolHarness(conn, reg, protocol)
	}()
	return ln, result
}

func serveProtocolHarness(conn net.Conn, vreg *version.Registry, protocol int32) error {
	reg, err := vreg.Load(protocol)
	if err != nil {
		return err
	}
	loginIDs, err := session.LoginIDsFromRegistry(reg, protocol)
	if err != nil {
		return err
	}
	handshake, err := compatReadFrame(conn)
	prefix := compatAppendVarInt([]byte{0}, int(protocol))
	if err != nil || !bytes.HasPrefix(handshake, prefix) || handshake[len(handshake)-1] != 2 {
		return fmt.Errorf("握手协议或目标状态不符")
	}
	// 按原版布局独立造期望值，不能让客户端登录画像同时决定测试对端的包体。
	wantStart := compatAppendString([]byte{0}, "CompatBot")
	switch {
	case protocol >= 764:
		wantStart = append(wantStart, make([]byte, 16)...)
	case protocol == 760:
		wantStart = append(wantStart, 0, 0)
	case protocol >= 759:
		wantStart = append(wantStart, 0)
	}
	if start, err := compatReadFrame(conn); err != nil || !bytes.Equal(start, wantStart) {
		return fmt.Errorf("登录开始字段不符")
	}
	var success []byte
	success = compatAppendVarInt(success, int(loginIDs.ClientboundSuccess))
	if protocol < 735 {
		success = compatAppendString(success, "00000000-0000-0000-0000-000000000001")
	} else {
		success = append(success, make([]byte, 16)...)
	}
	success = compatAppendString(success, "CompatBot")
	if protocol >= 759 {
		success = compatAppendVarInt(success, 0)
	}
	if protocol == 766 || protocol == 767 {
		success = append(success, 0)
	}
	if protocol >= 776 {
		success = append(success, make([]byte, 16)...)
	}
	if protocol >= 778 {
		// 兼容 harness 不启用 26.4 options 压缩，避免把测试帧切到压缩态。
		success = append(success, 0)
	}
	if err := compatWriteFrame(conn, success); err != nil {
		return err
	}
	if protocol >= 764 {
		ack, err := compatReadFrame(conn)
		if err != nil || !bytes.Equal(ack, []byte{3}) {
			return fmt.Errorf("login acknowledged 无效: %x", ack)
		}
		info, err := compatReadFrame(conn)
		expected := []byte("\x00\x05en_us\x0a\x00\x01\x7f\x01\x00\x01")
		if protocol >= 768 {
			expected = append(expected, 0)
		}
		if err != nil || !bytes.Equal(info, expected) {
			return fmt.Errorf("客户端设置无效")
		}
		if protocol >= 778 {
			modList, err := compatReadFrame(conn)
			if err != nil || !bytes.Equal(modList, []byte("\x02\x12minecraft:mod_list\x00")) {
				return fmt.Errorf("配置模组列表无效")
			}
		}
		if protocol >= 766 {
			offer := byte(0x0e)
			if protocol >= 777 {
				offer = 0x0f
			}
			if err := compatWriteFrame(conn, []byte{offer, 0}); err != nil {
				return err
			}
			if answer, err := compatReadFrame(conn); err != nil || !bytes.Equal(answer, []byte{7, 0}) {
				return fmt.Errorf("缺少已知数据包确认")
			}
		}
		finishID, ok := reg.PacketID("configuration", "toClient", "finish_configuration")
		if !ok {
			return fmt.Errorf("缺少 configuration finish_configuration")
		}
		if err := compatWriteFrame(conn, compatAppendVarInt(nil, int(finishID))); err != nil {
			return err
		}
		finishAck, ok := reg.PacketID("configuration", "toServer", "finish_configuration")
		if !ok {
			return fmt.Errorf("缺少 configuration serverbound finish_configuration")
		}
		if frame, err := compatReadFrame(conn); err != nil || !bytes.Equal(frame, compatAppendVarInt(nil, int(finishAck))) {
			return fmt.Errorf("完成配置的确认帧错误")
		}
	}
	playIDs, err := session.IDsFromRegistry(reg, protocol)
	if err != nil {
		return err
	}
	keepalive := compatAppendVarInt(nil, int(playIDs.ClientboundKeepalive))
	var payload []byte
	switch {
	case protocol <= 5:
		var raw [4]byte
		binary.BigEndian.PutUint32(raw[:], 0x01020304)
		payload = raw[:]
	case protocol < 340:
		payload = []byte{0xac, 0x02}
	default:
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], 0x0102030405060708)
		payload = raw[:]
	}
	keepalive = append(keepalive, payload...)
	if err := compatWriteFrame(conn, keepalive); err != nil {
		return err
	}
	response, err := compatReadFrame(conn)
	want := append(compatAppendVarInt(nil, int(playIDs.ServerboundKeepalive)), payload...)
	if err != nil || !bytes.Equal(response, want) {
		return fmt.Errorf("keepalive 回包无效: %x", response)
	}
	if protocol >= 777 {
		return checkInitialPose(conn, protocol)
	}
	return nil
}

func compatReadFrame(conn net.Conn) ([]byte, error) {
	varint := make([]byte, 0, 5)
	for len(varint) < 5 {
		var b [1]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return nil, err
		}
		varint = append(varint, b[0])
		if b[0]&0x80 == 0 {
			length, _ := compatDecodeVarInt(varint)
			if length < 0 || length > 16*1024*1024 {
				return nil, fmt.Errorf("frame 长度非法 %d", length)
			}
			out := make([]byte, length)
			_, err := io.ReadFull(conn, out)
			return out, err
		}
	}
	return nil, fmt.Errorf("frame 长度 varint 过长")
}

func compatWriteFrame(conn net.Conn, payload []byte) error {
	frame := compatAppendVarInt(nil, len(payload))
	frame = append(frame, payload...)
	_, err := conn.Write(frame)
	return err
}

func compatAppendVarInt(dst []byte, value int) []byte {
	for value >= 0x80 {
		dst = append(dst, byte(value)|0x80)
		value >>= 7
	}
	return append(dst, byte(value))
}

func compatAppendString(dst []byte, value string) []byte {
	dst = compatAppendVarInt(dst, len(value))
	return append(dst, value...)
}

func compatDecodeVarInt(buf []byte) (int, int) {
	value := 0
	for i, b := range buf {
		value |= int(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return value, i + 1
		}
	}
	return 0, -1
}

func checkInitialPose(conn net.Conn, protocol int32) error {
	// 原版 26.3 与 26.4 的进入世界包。26.4 起去掉种子与调试位，前一游戏模式改用可空编号。
	join := []byte{0x33, 0, 0, 0, 9, 0, 1}
	if protocol == 777 {
		join[0] = 0x32
	}
	join = append(join, "\x13minecraft:overworld"...)
	join = append(join, 5, 3, 3, 0, 1, 0, 0)
	join = append(join, "\x13minecraft:overworld"...)
	if protocol == 777 {
		join = append(join, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 0, 1, 0, 0, 63)
	} else {
		join = append(join, 0, 0, 1, 0, 0, 63)
	}
	join = append(join, 0, 0)

	if err := compatWriteFrame(conn, join); err != nil {
		return err
	}
	position := byte(0x4a)
	if protocol == 777 {
		position = 0x49
	}
	// 手写三个双精度值 0.5、-58、6.5，速度和视角为零。
	xyz := []byte{0x3f, 0xe0, 0, 0, 0, 0, 0, 0, 0xc0, 0x4d, 0, 0, 0, 0, 0, 0, 0x40, 0x1a, 0, 0, 0, 0, 0, 0}
	frame := append([]byte{position, 1}, xyz...)
	if err := compatWriteFrame(conn, append(frame, make([]byte, 36)...)); err != nil {
		return err
	}
	for _, want := range [][]byte{{0x21, 0}, append(append([]byte{0, 1}, xyz...), make([]byte, 8)...)} {
		got, err := compatReadFrame(conn)
		if err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("进服状态或传送确认错误 %x，期望 %x，错误 %v", got, want, err)
		}
	}
	return nil
}
