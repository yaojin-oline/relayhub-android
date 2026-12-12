package api

import (
	"encoding/json"
	"net/http"
	"relayhub/internal/service"
	"strings"
	"time"
)

func (s *Server) notificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/notifications/bind", s.handleNotifyBind)
	mux.HandleFunc("POST /api/notifications/verify", s.handleNotifyVerify)
	mux.HandleFunc("GET /api/notifications/bindings", s.handleNotifyBindings)
	mux.HandleFunc("DELETE /api/notifications/bindings/{channel}", s.handleNotifyUnbind)
}
func (s *Server) handleNotifyBind(w http.ResponseWriter, r *http.Request) {
	var in struct{ Channel, Address string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	ch, err := s.mgr.CreateNotifyBinding(r.Context(), strings.ToLower(strings.TrimSpace(in.Channel)), strings.TrimSpace(in.Address))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeOK(w, ch)
}
func (s *Server) handleNotifyVerify(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID, Code string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if err := s.mgr.VerifyNotifyEmail(r.Context(), in.ID, in.Code); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeOK(w, map[string]any{"verified": true})
}
func (s *Server) handleNotifyBindings(w http.ResponseWriter, r *http.Request) {
	b, err := s.mgr.Store().NotifyBindings(r.Context(), service.NotifyOwnerID)
	if err != nil {
		writeError(w, 500, "读取绑定失败")
		return
	}
	writeOK(w, b)
}
func (s *Server) handleNotifyUnbind(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.Store().UnbindNotify(r.Context(), service.NotifyOwnerID, r.PathValue("channel"), time.Now()); err != nil {
		writeError(w, 500, "解绑失败")
		return
	}
	writeOK(w, map[string]bool{"ok": true})
}
