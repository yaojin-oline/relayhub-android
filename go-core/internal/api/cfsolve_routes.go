package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"relayhub/internal/captcha"
)

type cfsolveToolInstaller interface {
	Status() (captcha.CfsolveStatus, error)
	Download(context.Context) (captcha.CfsolveDownloadResult, error)
}

var cfsolveInstaller cfsolveToolInstaller = captcha.NewCfsolveInstaller()

// StatusHandler returns a flat object, as required by /api/tools/cfsolve.
func StatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "cfsolve 接口不接受查询参数或 URL")
		return
	}
	status, err := cfsolveInstaller.Status()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(status)
}

// DownloadHandler accepts no input other than an optional empty JSON object.
// In particular, URL, mirror, path, repository and platform overrides are rejected.
func DownloadHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "cfsolve 下载接口不接受查询参数或 URL")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1025))
	if err != nil || len(body) > 1024 {
		writeError(w, http.StatusBadRequest, "cfsolve 下载请求体过大或不可读")
		return
	}
	if len(body) != 0 {
		var input map[string]json.RawMessage
		if err := json.Unmarshal(body, &input); err != nil || input == nil || len(input) != 0 {
			writeError(w, http.StatusBadRequest, "cfsolve 下载仅接受空请求或 {}，不接受 URL 等参数")
			return
		}
	}
	result, err := cfsolveInstaller.Download(r.Context())
	if err != nil {
		code := http.StatusBadGateway
		switch {
		case errors.Is(err, captcha.ErrCfsolveDownloadInProgress):
			code = http.StatusConflict
		case errors.Is(err, captcha.ErrCfsolveUnsupportedPlatform):
			code = http.StatusBadRequest
		}
		writeError(w, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(result)
}
