package http

import (
	"net/http"
	"time"

	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// positionBlockResponse is a PositionBlock on the wire (invariant 6, ADR 0007): its opaque id and the
// storage job that found the mismatch. No rack position (invariant 6).
type positionBlockResponse struct {
	BlockID      string    `json:"block_id"`
	StorageJobID string    `json:"storage_job_id"`
	Reason       string    `json:"reason"`
	BlockedAt    time.Time `json:"blocked_at"`
}

type positionBlockList struct {
	Items []positionBlockResponse `json:"items"`
}

type releaseRequest struct {
	ReleasedBy string `json:"released_by"`
}

type releaseResponse struct {
	positionBlockResponse
	ReleasedBy *string `json:"released_by,omitempty"`
}

func toBlock(b storagemap.Block) positionBlockResponse {
	return positionBlockResponse{BlockID: b.ID, StorageJobID: b.StorageJobID, Reason: b.Reason, BlockedAt: b.BlockedAt.UTC()}
}

func (s *Server) handleListPositionBlocks(w http.ResponseWriter, r *http.Request) {
	p, err := params(r, "asrsId")
	if err != nil {
		writeError(w, r, err)
		return
	}
	bs, err := s.Service.PositionBlocks(r.Context(), p["asrsId"])
	if err != nil {
		writeError(w, r, err)
		return
	}
	out := positionBlockList{Items: make([]positionBlockResponse, 0, len(bs))}
	for _, b := range bs {
		out.Items = append(out.Items, toBlock(b))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleReleasePositionBlock puts a blocked position back into use. The body is optional; it
// names who released it.
func (s *Server) handleReleasePositionBlock(w http.ResponseWriter, r *http.Request) {
	p, err := params(r, "asrsId", "blockId")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var body releaseRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &body); err != nil {
			writeError(w, r, err)
			return
		}
		if body.ReleasedBy != "" {
			if err := rejectNUL("released_by", body.ReleasedBy); err != nil {
				writeError(w, r, err)
				return
			}
		}
	}
	b, err := s.Service.ReleasePositionBlock(r.Context(), p["asrsId"], p["blockId"], body.ReleasedBy)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, releaseResponse{positionBlockResponse: toBlock(b), ReleasedBy: optional(body.ReleasedBy)})
}
