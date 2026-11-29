package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) inspectUserInvite(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	out, err := h.S.InspectUserInvite(r.Context(), code)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) testMailProvider(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	var in struct {
		To string `json:"to"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	res, err := h.S.TestMailProvider(r.Context(), in.To)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Server) listPeerBackupsS2S(w http.ResponseWriter, r *http.Request) {
	peer, err := h.S.VerifyS2SRequest(r.Context(), r, nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	subdir := r.URL.Query().Get("subdir")
	items, err := h.S.ListPeerBackupBlobs(r.Context(), peer, subdir)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) fetchPeerBackupS2S(w http.ResponseWriter, r *http.Request) {
	peer, err := h.S.VerifyS2SRequest(r.Context(), r, nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rel := r.URL.Query().Get("rel")
	blob, err := h.S.FetchPeerBackupBlob(r.Context(), peer, rel)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(blob)
}

func (h *Server) verifyMutualBackup(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	res, err := h.S.VerifyMutualBackup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Server) restoreMutualBackup(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	var in struct {
		RestoreRel string `json:"restore_rel"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	res, err := h.S.RestoreMutualBackup(r.Context(), chi.URLParam(r, "id"), in.RestoreRel)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Server) updateMutualBackupSchedule(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	var in core.BackupScheduleIn
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON"})
		return
	}
	out, err := h.S.UpdateMutualBackupSchedule(r.Context(), chi.URLParam(r, "id"), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) joinP2PSession(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(chi.URLParam(r, "code"))
	out, err := h.S.GetP2PSession(r.Context(), code)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) signalP2PByCode(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(chi.URLParam(r, "code"))
	var in struct {
		AnswerSDP     string                  `json:"answer_sdp"`
		KemCiphertext string                  `json:"kem_ciphertext"`
		IceCandidate  string                  `json:"ice_candidate"`
		Status        string                  `json:"status"`
		ReceiverCert  *core.DeviceCertificate `json:"receiver_cert"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON"})
		return
	}
	out, err := h.S.SignalP2PSession(r.Context(), core.Actor{}, code, in.AnswerSDP, in.KemCiphertext, in.IceCandidate, in.Status, in.ReceiverCert)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) extensionQueueStatus(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ExtensionQueueStatus(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) setAutoIndexConfig(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	var in core.AutoIndexConfig
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON"})
		return
	}
	out, err := h.S.SetAutoIndexConfig(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
