package main

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// 报告只保存本地执行事实。请求标识来自运行时，控制端可与服务端对同一标识计算的摘要做关联。
func reportRef(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:12])
}

type runSummary struct {
	RunRef          string          `json:"runRef"`
	ScenarioRef     string          `json:"scenarioRef"`
	ServerAssertion string          `json:"serverAssertion"`
	DurationMS      int64           `json:"durationMs"`
	ExitCode        int             `json:"exitCode"`
	FailedBot       int             `json:"failedBot,omitempty"`
	Members         []memberSummary `json:"members"`
}

type phaseSummary struct {
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	At     string `json:"at,omitempty"`
}

type memberSummary struct {
	Bot        int              `json:"bot"`
	Group      int              `json:"group"`
	GroupRef   string           `json:"groupRef"`
	Generation int64            `json:"generation"`
	DurationMS int64            `json:"durationMs"`
	Main       phaseSummary     `json:"main"`
	OnFailure  phaseSummary     `json:"onFailure"`
	Cleanup    phaseSummary     `json:"cleanup"`
	Attempts   []attemptSummary `json:"attempts,omitempty"`
	Omitted    int              `json:"omitted,omitempty"`
}

type attemptSummary struct {
	Phase      string `json:"phase"`
	At         string `json:"at"`
	Generation int64  `json:"generation"`
	Attempt    int64  `json:"attempt"`
	Status     string `json:"status"`
	Code       string `json:"code,omitempty"`
	RequestRef string `json:"requestRef,omitempty"`
	Response   string `json:"response,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

func (p *filePlan) newSummary() *runSummary {
	out := &runSummary{
		RunRef: reportRef(newRunID()), ScenarioRef: reportRef(p.Groups[0].Scenario.Key),
		ServerAssertion: "not_evaluated", Members: make([]memberSummary, len(p.Schedule)),
	}
	for _, slot := range p.Schedule {
		g := p.Groups[slot.Group]
		m := &out.Members[slot.Bot-1]
		m.Bot, m.Group, m.GroupRef = slot.Bot, slot.Group, reportRef(g.Name)
		m.Main.Status = "not_started"
		m.OnFailure.Status = "not_configured"
		m.Cleanup.Status = "not_configured"
		if g.onFailure != nil {
			m.OnFailure.Status = "skipped"
		}
		if g.cleanup != nil {
			m.Cleanup.Status = "skipped"
		}
	}
	return out
}

func (p *phaseSummary) finish(problem *configError) {
	if problem == nil {
		p.Status = "succeeded"
		return
	}
	p.Status, p.At, p.Code = "failed", problem.At, problem.Code
	switch problem.Code {
	case "RUN_CANCELLED":
		p.Status = "cancelled"
	case "RUN_TIMEOUT", "CLEANUP_TIMEOUT", "FAILURE_TIMEOUT", "RESPONSE_TIMEOUT", "STEP_TIMEOUT", "BARRIER_TIMEOUT", "CONNECT_TIMEOUT":
		p.Status = "timed_out"
	}
}

// 不复制引擎的原始事件、响应、用户名、命令或错误原文。每名成员保留最近 64 个终态。
func (e *fileExecution) recordAttempt(ev actionEvent, step scenarioStep) {
	if e.member == nil || ev.Status == "running" {
		return
	}
	m := e.member
	a := attemptSummary{Phase: e.phase, At: e.group.Sources[ev.StepID], Generation: ev.Generation, Attempt: ev.Attempt,
		Status: ev.Status, Code: ev.ErrorCode, DurationMS: max(0, ev.DurationMS)}
	if step.Type == "wait_response" {
		a.Response = "unconfirmed"
		if ev.Status == "succeeded" {
			a.Response = "matched"
		}
		if ev.ErrorCode == "RESPONSE_TYPE" || ev.ErrorCode == "RESPONSE_MISSING" {
			a.Response = "invalid"
		}
		if e.sentRequests[ev.ActionRunID] {
			a.RequestRef = reportRef(ev.ActionRunID)
			delete(e.sentRequests, ev.ActionRunID)
		}
	}
	if len(m.Attempts) >= 64 {
		copy(m.Attempts, m.Attempts[1:])
		m.Attempts = m.Attempts[:63]
		m.Omitted++
	}
	m.Attempts = append(m.Attempts, a)
}

func (m *memberSummary) finish(start time.Time, problem *configError) {
	m.DurationMS = time.Since(start).Milliseconds()
	if m.Main.Status == "not_started" {
		m.Main.finish(problem)
		if m.Cleanup.Status == "skipped" {
			m.Cleanup.Status = "unavailable"
		}
		if m.OnFailure.Status == "skipped" && problem != nil && problem.Code != "RUN_CANCELLED" {
			m.OnFailure.Status = "unavailable"
		}
	}
}
