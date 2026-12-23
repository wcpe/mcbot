package main

import (
	"context"
	"encoding/json"
	"strings"

	pb "github.com/wcpe/JianManager/proto/botworkerpb"
)

func (s *grpcSink) Action(e actionEvent) {
	var result string
	if e.Result != nil {
		if raw, err := json.Marshal(e.Result); err == nil {
			result = string(raw)
		}
	}
	payload := &pb.ActionEventPayload{BotId: validUTF8(e.BotID), SessionId: validUTF8(e.SessionID), Generation: e.Generation, ActionRunId: validUTF8(e.ActionRunID), StepId: validUTF8(e.StepID), Attempt: e.Attempt,
		Status:    pb.ActionStatus(pb.ActionStatus_value["ACTION_STATUS_"+strings.ToUpper(e.Status)]),
		ErrorCode: pb.ActionErrorCode(pb.ActionErrorCode_value["ACTION_ERROR_CODE_"+e.ErrorCode]),
		Message:   validUTF8(e.Message), CorrelationToken: validUTF8(e.CorrelationToken), DurationMs: e.DurationMS, ObservedAtUnixMs: e.ObservedAt, ResultJson: validUTF8(result)}
	s.broadcast(&pb.BotWorkerEvent{WorkerEpochGeneration: int64(s.rt.workerEpochGen), Payload: &pb.BotWorkerEvent_ActionEvent{ActionEvent: payload}})
}

func (s *grpcSink) Progress(e scriptProgress) {
	payload := &pb.ScriptProgressPayload{
		ScriptId: validUTF8(e.ScriptID), Status: validUTF8(e.Status), Progress: int64(e.Progress), Total: int64(e.Total),
		BotId: validUTF8(e.BotID), Step: validUTF8(e.Step), Error: validUTF8(e.Error),
	}
	s.broadcast(&pb.BotWorkerEvent{WorkerEpochGeneration: int64(s.rt.workerEpochGen), Payload: &pb.BotWorkerEvent_ScriptProgress{ScriptProgress: payload}})
}

func (s *grpcSink) Scheduled(e scheduleResult) {
	payload := &pb.CommandScheduleResultPayload{
		RunId: validUTF8(e.RunID), RunUuid: validUTF8(e.RunUUID), BotUuid: validUTF8(e.BotUUID), Generation: e.Generation, StepId: validUTF8(e.StepID),
		ScheduleRunId: validUTF8(e.ScheduleRunID), ActionRunId: validUTF8(e.ActionRunID), CorrelationToken: validUTF8(e.CorrelationToken),
		CommandId: validUTF8(e.CommandID), Occurrence: e.Occurrence, Attempt: e.Attempt, DurationMs: e.DurationMS, ObservedAtUnixMs: e.ObservedAtUnixMS,
		Status:    pb.CommandScheduleResultStatus(pb.CommandScheduleResultStatus_value["COMMAND_SCHEDULE_RESULT_STATUS_"+strings.ToUpper(e.Status)]),
		ErrorCode: validUTF8(e.ErrorCode), Message: validUTF8(e.Message)}
	if e.PlannedAtUnixMS != nil {
		payload.PlannedAtUnixMs = *e.PlannedAtUnixMS
	}
	if e.SentAtUnixMS != nil {
		payload.SentAtUnixMs = *e.SentAtUnixMS
	}
	for _, x := range e.AttemptErrors {
		payload.AttemptErrors = append(payload.AttemptErrors, &pb.CommandAttemptError{Attempt: x.Attempt, ErrorCode: validUTF8(x.ErrorCode), Message: validUTF8(x.Message), ObservedAtUnixMs: x.ObservedAtUnixMS})
	}
	s.broadcast(&pb.BotWorkerEvent{WorkerEpochGeneration: int64(s.rt.workerEpochGen), Payload: &pb.BotWorkerEvent_CommandScheduleResult{CommandScheduleResult: payload}})
}

func (s *botWorkerServer) SetBehavior(_ context.Context, r *pb.SetBehaviorRequest) (*pb.SetBehaviorResponse, error) {
	if err := s.rt.setBehavior(r.BotId, r.Behavior, r.Target, json.RawMessage(r.ConfigJson)); err != nil {
		s.rt.emitBotErrorFor(err, r.BotId)
		return &pb.SetBehaviorResponse{Error: validUTF8(err.Error())}, nil
	}
	return &pb.SetBehaviorResponse{Accepted: true}, nil
}
func (s *botWorkerServer) RunScript(_ context.Context, r *pb.RunScriptRequest) (*pb.RunScriptResponse, error) {
	steps := make([]operation, len(r.Steps))
	for n, x := range r.Steps {
		steps[n] = operation{Action: x.Action, Text: x.Text, Message: x.Message, Command: x.Command, Duration: x.DurationMs}
		if x.Pos != nil {
			steps[n].Pos = &point{x.Pos.X, x.Pos.Y, x.Pos.Z}
		}
	}
	if err := s.rt.runScript(r.ScriptId, r.BotIds, steps); err != nil {
		s.rt.emitBotErrorFor(err, "")
		return &pb.RunScriptResponse{Error: validUTF8(err.Error())}, nil
	}
	return &pb.RunScriptResponse{Accepted: true}, nil
}
func (s *botWorkerServer) StopScript(_ context.Context, r *pb.StopScriptRequest) (*pb.StopScriptResponse, error) {
	if err := s.rt.stopScript(r.ScriptId); err != nil {
		s.rt.emitBotErrorFor(err, "")
		return &pb.StopScriptResponse{Error: validUTF8(err.Error())}, nil
	}
	return &pb.StopScriptResponse{Accepted: true}, nil
}
func (s *botWorkerServer) SignalActions(_ context.Context, r *pb.SignalActionsRequest) (*pb.SignalActionsResponse, error) {
	out := &pb.SignalActionsResponse{}
	signals := make([]actionSignal, 0, len(r.Signals))
	for _, sig := range r.Signals {
		signals = append(signals, actionSignal{SignalID: sig.SignalId, BotID: sig.BotId, SessionID: sig.SessionId, Generation: sig.Generation, ActionRunID: sig.ActionRunId, StepID: sig.StepId, Type: sig.Type, CorrelationToken: sig.CorrelationToken, Payload: json.RawMessage(sig.PayloadJson), ObservedAt: sig.ObservedAtUnixMs})
	}
	for _, item := range s.rt.signalBatch(signals) {
		out.Results = append(out.Results, &pb.SignalItemResult{SignalId: item.SignalID, Accepted: item.Accepted, Skipped: item.Skipped, Status: item.Status, ErrorCode: item.ErrorCode, Error: item.Error})
	}
	return out, nil
}

func (s *botWorkerServer) ApplyCommandSchedules(_ context.Context, r *pb.ApplyCommandSchedulesRequest) (*pb.ApplyCommandSchedulesResponse, error) {
	out := &pb.ApplyCommandSchedulesResponse{}
	for _, x := range r.Items {
		q := scheduleRequest{scheduleKey: scheduleKey{x.RunUuid, x.BotUuid, x.Generation, x.StepId, x.ScheduleRunId}, RunID: x.RunId, CorrelationToken: x.CorrelationToken, StartMode: x.StartMode, ScheduleStartAtUnixMS: x.ScheduleStartAtUnixMs, BarrierKey: x.BarrierKey, RunDeadlineUnixMS: x.RunDeadlineUnixMs, JitterSeed: x.JitterSeed}
		if x.Plan != nil {
			q.Plan.DurationMS, q.Plan.JitterMS = x.Plan.DurationMs, x.Plan.JitterMs
			for _, o := range x.Plan.Occurrences {
				q.Plan.Occurrences = append(q.Plan.Occurrences, occurrence{occurrenceKey{o.CommandId, o.Occurrence}, o.BaseAtMs, o.JitterOffsetMs, o.ActionRunId, o.Command})
			}
		}
		for _, k := range x.SkipOccurrences {
			q.SkipOccurrences = append(q.SkipOccurrences, occurrenceKey{k.CommandId, k.Occurrence})
		}
		v := s.rt.schedule("command-schedule", q)
		out.Results = append(out.Results, &pb.CommandScheduleItemResult{ScheduleRunId: validUTF8(v.ScheduleRunID), Accepted: v.Accepted, AlreadyCancelled: v.AlreadyCancelled, ErrorCode: validUTF8(v.ErrorCode), Error: validUTF8(v.Error)})
	}
	return out, nil
}

func (s *botWorkerServer) ReleaseCommandSchedules(_ context.Context, r *pb.ReleaseCommandSchedulesRequest) (*pb.ReleaseCommandSchedulesResponse, error) {
	out := &pb.ReleaseCommandSchedulesResponse{}
	for _, x := range r.Items {
		v := s.rt.schedule("command-schedule-release", scheduleRequest{scheduleKey: scheduleKey{x.RunUuid, x.BotUuid, x.Generation, x.StepId, x.ScheduleRunId}, BarrierKey: x.BarrierKey, ReleaseAtUnixMS: x.ReleaseAtUnixMs})
		out.Results = append(out.Results, &pb.CommandScheduleReleaseResult{ScheduleRunId: validUTF8(v.ScheduleRunID), Accepted: v.Accepted, AlreadyReleased: v.AlreadyReleased, ErrorCode: validUTF8(v.ErrorCode), Error: validUTF8(v.Error)})
	}
	return out, nil
}

func (s *botWorkerServer) CancelCommandSchedules(_ context.Context, r *pb.CancelCommandSchedulesRequest) (*pb.CancelCommandSchedulesResponse, error) {
	out := &pb.CancelCommandSchedulesResponse{}
	for _, x := range r.Items {
		v := s.rt.schedule("command-schedule-cancel", scheduleRequest{scheduleKey: scheduleKey{x.RunUuid, x.BotUuid, x.Generation, x.StepId, x.ScheduleRunId}, CorrelationToken: x.CorrelationToken})
		out.Results = append(out.Results, &pb.CommandScheduleCancelResult{ScheduleRunId: validUTF8(v.ScheduleRunID), Accepted: v.Accepted, AlreadyCancelled: v.AlreadyCancelled, ErrorCode: validUTF8(v.ErrorCode), Error: validUTF8(v.Error)})
	}
	return out, nil
}
