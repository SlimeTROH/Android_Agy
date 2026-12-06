package relay

import (
	"encoding/json"

	"github.com/androidagy/androidagy/pkg/protocol"
)

type retainedFrame struct {
	frame protocol.Envelope
	bytes int
}

type replayBuffer struct {
	frames         []retainedFrame
	first          int
	count          int
	bytes          int
	latest         uint64
	droppedThrough uint64
}

func (r *replayBuffer) dropFirst() {
	entry := &r.frames[r.first]
	r.bytes -= entry.bytes
	r.droppedThrough = entry.frame.Seq
	*entry = retainedFrame{}
	r.first = (r.first + 1) % len(r.frames)
	r.count--
}

func (r *replayBuffer) add(frame protocol.Envelope, size, maxBytes int) {
	r.latest = frame.Seq
	for r.count > 0 && (r.count == len(r.frames) || r.bytes+size > maxBytes) {
		r.dropFirst()
	}
	if size > maxBytes {
		r.droppedThrough = frame.Seq
		return
	}
	index := (r.first + r.count) % len(r.frames)
	r.frames[index] = retainedFrame{frame: frame, bytes: size}
	r.count++
	r.bytes += size
}

func (s *Server) retainLocked(state *hostState, frame protocol.Envelope) {
	buffer := state.sessions[frame.SessionID]
	if buffer == nil {
		if len(state.sessions) >= s.config.ReplaySessions {
			var oldestID string
			var oldestSeq uint64
			for id, current := range state.sessions {
				if oldestID == "" || current.latest < oldestSeq {
					oldestID, oldestSeq = id, current.latest
				}
			}
			delete(state.sessions, oldestID)
		}
		buffer = &replayBuffer{frames: make([]retainedFrame, s.config.ReplayEvents)}
		state.sessions[frame.SessionID] = buffer
	}
	encoded, _ := json.Marshal(frame)
	buffer.add(frame, len(encoded)+1, s.config.ReplayBytes)
}

func (s *Server) replayLocked(client *peer, request protocol.Envelope) {
	var options protocol.ReplayRequest
	if request.SessionID == "" || len(request.Data) != 0 && json.Unmarshal(request.Data, &options) != nil {
		client.enqueue(protocol.Failure(request, protocol.CodeBadRequest, "session ID and a valid replay cursor are required"))
		return
	}
	result := protocol.ReplayResponse{Events: make([]protocol.Envelope, 0), Gap: options.AfterSeq > 0}
	if state := s.hosts[client.hostID]; state != nil {
		if buffer := state.sessions[request.SessionID]; buffer != nil {
			result = buffer.replay(options.AfterSeq)
		}
	}
	client.enqueue(request.Reply(result))
}

func (r *replayBuffer) replay(after uint64) protocol.ReplayResponse {
	result := protocol.ReplayResponse{Events: make([]protocol.Envelope, 0, r.count), LatestSeq: r.latest}
	if r.count > 0 {
		result.OldestSeq = r.frames[r.first].frame.Seq
	}
	result.Gap = after < r.droppedThrough || after > r.latest ||
		after != 0 && r.droppedThrough == 0 && after < result.OldestSeq
	for index := 0; index < r.count; index++ {
		frame := r.frames[(r.first+index)%len(r.frames)].frame
		if frame.Seq > after || after > r.latest {
			result.Events = append(result.Events, frame)
		}
	}
	return result
}
