package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcbot/ipcclient"
	"github.com/wcpe/mcproto/data"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/version"
)

const ipcActionNotReady = "ACTION_NOT_READY"

func newIPCSession() *ipcSession {
	return &ipcSession{
		ctx:        context.Background(),
		registry:   version.NewRegistry(),
		byProtocol: make(map[int32]ipcActionSet),
	}
}

// 只在控制循环内建立索引。所有 Bot 共享连接时的协议表，重复查询不重解 schema。
func (s *ipcSession) protocolActions(protocol int32) (ipcActionSet, error) {
	if actions, ok := s.byProtocol[protocol]; ok {
		return actions, nil
	}
	reg, err := s.registry.Load(protocol)
	if err != nil {
		return nil, err
	}
	caps, ok := version.Describe(protocol)
	if !ok {
		return nil, fmt.Errorf("不支持的游戏协议 %d", protocol)
	}
	actions := make(ipcActionSet, len(ipcActions))
	for name, spec := range ipcActions {
		// 只调整连接自己的动作副本，不污染其他协议或全局注册表。
		spec.packet = caps.Layout.ActionPacket(name, spec.packet)
		if spec.packet != "" {
			if _, ok := reg.PacketID("play", "toServer", spec.packet); !ok {
				continue
			}
		}
		actions[name] = spec
	}
	s.byProtocol[protocol] = actions
	return actions, nil
}

// 离线预检只检查编译进来的处理器和所选协议。带 Bot 的预检与协商后的动作共用准入条件。
func (actions ipcActionSet) check(name string, ready bot.ActionReadiness, state string) *bot.ActionError {
	if _, ok := ipcActions[name]; !ok {
		return &bot.ActionError{Code: bot.ActionErrorUnsupported, Message: "普通 IPC 未注册该动作"}
	}
	if state == "disconnected" {
		return &bot.ActionError{Code: bot.ActionErrorNotConnected, Message: "机器人未连接"}
	}
	if _, ok := actions[name]; !ok {
		return &bot.ActionError{Code: bot.ActionErrorUnsupported, Message: "当前游戏协议不支持动作 " + name}
	}
	if state == "offline" {
		return nil
	}
	switch {
	case !ready.Play:
		return &bot.ActionError{Code: ipcActionNotReady, Message: "连接尚未进入可操作的 play 阶段"}
	case name == bot.ActionMoveTo && !ready.CanWalk:
		return &bot.ActionError{Code: ipcActionNotReady, Message: "尚无有效位置、已死亡或正在追击"}
	case name == "jump" && !ready.CanJump:
		return &bot.ActionError{Code: ipcActionNotReady, Message: "跳跃需要有效位置、存活并落地"}
	}
	return nil
}

func (s *ipcSession) capabilities(c ipcCommand, x *ipcBot) ipcEvent {
	ev := ipcEvent{Event: "protocol_error", ID: c.ID, RequestID: c.RequestID, IPCVersion: ipcclient.ProtocolVersion}
	protocol := c.EffectiveGameProtocol()
	scope, state := "offline", "offline"
	var ready bot.ActionReadiness
	if c.ID == "" {
		if protocol == 0 {
			protocol = 763
		}
	} else {
		scope, state = "connection", "disconnected"
		if x != nil {
			ev.Generation = x.generation
			if protocol != 0 && protocol != x.b.Protocol {
				ev.ErrorCode, ev.Error = "game_protocol_mismatch", "指定协议号与机器人当前连接不符"
				ev.GameProtocol = x.b.Protocol
				return ev
			}
			protocol, state = x.b.Protocol, "connected"
			ready = x.readiness()
		}
	}
	ev.GameProtocol = protocol
	var actions ipcActionSet
	if protocol != 0 {
		var err error
		actions, err = s.protocolActions(protocol)
		if err != nil {
			ev.ErrorCode, ev.Error = "game_protocol_unsupported", "无法加载指定游戏协议"
			return ev
		}
	}
	for i, name := range c.RequiredActions {
		if err := actions.check(name, ready, state); err != nil {
			ev.Event, ev.ErrorCode, ev.Error = "action_error", err.Code, err.Message
			// 由下标定位失败项，避免把误填的路径或其他私有输入写进编排日志。
			index := i
			ev.RequiredActionIndex = &index
			if _, registered := ipcActions[name]; registered {
				ev.Action = name
			}
			return ev
		}
	}
	caps := &ipcclient.Capabilities{
		Scope: scope, Transport: ipcclient.TransportName, ApplicationVersion: ipcApplicationVersion(),
		IPCVersion: ipcclient.ProtocolVersion, GameProtocol: protocol, GameVersion: data.GameVersion[protocol],
		SupportedGameProtocols: slices.Clone(data.Versions), ProtocolSupported: actions != nil,
		ConnectionState: state, SessionReady: ready.Play,
		CLIModProfiles:   []string{"vanilla", string(modproto.LoaderFabric), string(modproto.LoaderForge), string(modproto.LoaderNeoForge)},
		IPCSpawnProfiles: []string{"vanilla"}, WorkerFeatures: workerFeatures(),
		Actions: make([]ipcclient.CapabilityAction, 0, len(ipcActionNames)),
		Events: []string{ipcclient.IPCActionEvent, "action_error", "behavior_changed", "capabilities",
			"connect_failed", "connected", "disconnected", "exiting", "inventory", "login", "message", "negotiated", "payload", "pong", "protocol_error", "ready", "reconnect", "respawned", "spawned",
			"state", "subscribed", "telemetry", "unsubscribed"},
		EventStream: ipcStreamCapabilities(),
	}
	if info, ok := version.Describe(protocol); ok {
		caps.GameVersionAliases = slices.Clone(info.GameAliases)
		caps.ServerJavaMajor = info.ServerJavaMajor
		caps.GameProtocolStatus = "stable"
		if x != nil {
			caps.ServerHandshake = x.b.ServerHandshake()
		}
		caps.GameFeatures = make(map[string]string, len(info.Features))
		for feature, status := range info.Features {
			caps.GameFeatures[feature] = string(status)
		}
		if !bot.SupportsModProfile(protocol, modproto.LoaderFabric) {
			caps.CLIModProfiles = []string{"vanilla"}
		}
		caps.IPCSpawnProfiles = slices.Clone(caps.CLIModProfiles)
	}
	var history *ipcMessageHistory
	if x != nil {
		history = &x.messages
	}
	caps.MessageHistory = history.snapshot()
	for _, name := range ipcActionNames {
		action, supported := actions[name]
		item := ipcclient.CapabilityAction{Name: name, WirePacket: action.packet, RequiresConnection: true, SupportsAsync: true, ProtocolSupported: supported}
		if err := actions.check(name, ready, state); err != nil {
			item.UnavailableReason = err.Code
		} else if state == "offline" {
			item.UnavailableReason = bot.ActionErrorNotConnected
		} else {
			item.Available = true
		}
		caps.Actions = append(caps.Actions, item)
	}
	ev.Event, ev.Capabilities = "capabilities", caps
	return ev
}

func runCapabilities(args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("mcbot capabilities", flag.ContinueOnError)
	// flag 默认会把解析失败的原始值写到错误输出，能力查询仅报告参数类别。
	flags.SetOutput(io.Discard)
	jsonOutput := flags.Bool("json", false, "输出机器可读 JSON")
	protocolArg := flags.String("protocol", "763", "协议号或游戏版本（例如 767 或 1.21.1）")
	var required []string
	flags.Func("require", "预检必需的普通 IPC 动作，逗号分隔，可重复", func(value string) error {
		for name := range strings.SplitSeq(value, ",") {
			required = append(required, strings.TrimSpace(name))
		}
		return nil
	})
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			flags.SetOutput(errOut)
			flags.Usage()
			return 0
		}
		fmt.Fprintln(errOut, "CLI_INVALID_ARGUMENT capabilities 参数无效，请使用 --help 查看用法")
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(errOut, "CLI_INVALID_ARGUMENT capabilities 不接受位置参数")
		return 2
	}
	if i := slices.Index(required, ""); i >= 0 {
		fmt.Fprintf(errOut, "CLI_INVALID_ARGUMENT required_actions[%d] 必需动作名不能为空\n", i)
		return 2
	}
	protocol, ok := version.Resolve(*protocolArg)
	if !ok {
		fmt.Fprintln(errOut, "game_protocol_unsupported 不支持的协议号或游戏版本")
		return 2
	}
	event := newIPCSession().capabilities(ipcCommand{GameProtocol: protocol, RequiredActions: required}, nil)
	caps := event.Capabilities
	if caps == nil {
		if event.RequiredActionIndex != nil {
			fmt.Fprintf(errOut, "%s required_actions[%d] %s\n", event.ErrorCode, *event.RequiredActionIndex, event.Error)
		} else {
			fmt.Fprintln(errOut, event.ErrorCode, event.Error)
		}
		return 2
	}
	var err error
	if *jsonOutput {
		err = json.NewEncoder(out).Encode(caps)
	} else {
		var supported []string
		for _, action := range caps.Actions {
			if action.ProtocolSupported {
				supported = append(supported, action.Name)
			}
		}
		_, err = fmt.Fprintf(out, "mcbot %s · %s %s · Minecraft %s (%d)\n普通 IPC 动作（需连接） %s\n事件 %s\n直连 CLI 画像 %s\nIPC spawn 画像 %s\nWorker %s\n",
			caps.ApplicationVersion, caps.Transport, ipcclient.ProtocolVersionName, caps.GameVersion, caps.GameProtocol,
			strings.Join(supported, ", "), strings.Join(caps.Events, ", "), strings.Join(caps.CLIModProfiles, ", "),
			strings.Join(caps.IPCSpawnProfiles, ", "), strings.Join(caps.WorkerFeatures, ", "))
	}
	if err != nil {
		fmt.Fprintln(errOut, "output_error 输出能力信息失败")
		return 1
	}
	return 0
}
