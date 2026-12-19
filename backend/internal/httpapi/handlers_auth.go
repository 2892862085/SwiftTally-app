package httpapi

import (
	"math"
	"net/http"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 登录与偏好 ----

func (s *Server) passwordAuth(register bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if appErr := checkOrigin(r); appErr != nil {
			writeError(w, r, appErr)
			return
		}
		if appErr := validateIdempotencyKey(r); appErr != nil {
			writeError(w, r, appErr)
			return
		}
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			Name     string `json:"display_name,omitempty"`
			Code     string `json:"code,omitempty"`
			Token    string `json:"turnstile,omitempty"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if _, appErr := readBodyInto(r, &in); appErr != nil {
			writeError(w, r, appErr)
			return
		}
		authenticate, status := s.Auth.Login, http.StatusOK
		if register {
			authenticate, status = s.Auth.Register, http.StatusCreated
		}
		meta := service.LoginMeta{IP: clientIP(r), Browser: browserName(r.UserAgent())}
		if register {
			if e := s.verifyRegistration(r, &meta, in.Email, in.Name, in.Code, in.Token); e != nil {
				writeError(w, r, e)
				return
			}
		}
		sess, sessionID, appErr := authenticate(r.Context(), in.Email, in.Password, meta)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		s.writeSessionCookie(w, sessionID, sess.ExpiresAt)
		writeJSON(w, status, sess)
	}
}

func (s *Server) writeSessionCookie(w http.ResponseWriter, id string, expiry time.Time) {
	w.Header().Set("Cache-Control", "no-store")
	maxAge := int(math.Ceil(time.Until(expiry).Seconds()))
	if maxAge <= 0 {
		maxAge = -1
		id = ""
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: id, Path: "/", Expires: expiry.UTC(), MaxAge: maxAge, HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteLaxMode})
}

func (s *Server) recordActivity(w http.ResponseWriter, r *http.Request) {
	sess, e := s.requireMutation(r)
	if e != nil {
		writeError(w, r, e)
		return
	}
	expiry, e := s.Auth.RecordActivity(r.Context(), sess.SessionID)
	if e != nil {
		writeError(w, r, e)
		return
	}
	s.writeSessionCookie(w, sess.SessionID, expiry)
	writeJSON(w, http.StatusOK, result{"expires_at": expiry})
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		if _, err := r.Cookie(sessionCookieName); err == nil && appErr.Code == domain.CodeSessionExpired {
			s.writeSessionCookie(w, "", time.Unix(1, 0))
		}
		writeError(w, r, appErr)
		return
	}
	var defaultBookID string
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT b.id FROM books b
		   JOIN members m ON m.book_id = b.id AND m.user_id = ?
		  WHERE b.kind = 'personal' AND b.state = 'active'
		  ORDER BY b.created_at LIMIT 1`), sess.UserID).Scan(&defaultBookID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取默认账本失败"))
		return
	}
	// Synchronize pre-upgrade cookies without extending the stored deadline.
	s.writeSessionCookie(w, sess.SessionID, sess.ExpiresAt)
	writeJSON(w, http.StatusOK, service.Session{
		User:          service.Person{Admin: sess.Admin, ID: sess.UserID, Email: sess.Email, DisplayName: sess.Name},
		CSRFToken:     sess.CSRFToken,
		ExpiresAt:     sess.ExpiresAt,
		DefaultBookID: defaultBookID,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if appErr := s.Auth.RevokeSession(r.Context(), sess.SessionID); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	s.writeSessionCookie(w, "", time.Unix(1, 0))
	writeJSON(w, http.StatusOK, ack("", "logged_out", 0))
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var st struct {
		HideAmounts    bool
		OfflineEnabled bool
		AIEnabled      bool
		Reminder       bool
		Version        int64
	}
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT hide_amounts, offline_enabled, ai_enabled, reminder_enabled, version
		   FROM user_settings WHERE user_id = ?`), sess.UserID).
		Scan(&st.HideAmounts, &st.OfflineEnabled, &st.AIEnabled, &st.Reminder, &st.Version)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取个人偏好失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"timezone":        "Asia/Shanghai",
		"hide_amounts":    st.HideAmounts,
		"offline_enabled": st.OfflineEnabled,
		"ai_enabled":      st.AIEnabled,
		"notify":          st.Reminder,
		"version":         st.Version,
	})
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Timezone       string `json:"timezone"`
		HideAmounts    bool   `json:"hide_amounts"`
		OfflineEnabled bool   `json:"offline_enabled"`
		AIEnabled      bool   `json:"ai_enabled"`
		Notify         bool   `json:"notify"`
		QuietStart     string `json:"quiet_start,omitempty"`
		QuietEnd       string `json:"quiet_end,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}

	var current int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM user_settings WHERE user_id = ? FOR UPDATE`), sess.UserID).Scan(&current)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取个人偏好失败"))
		return
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("个人偏好已被更新，请核对后重试", current))
		return
	}

	newVersion := current + 1
	// 关闭 AI 时同时停用以后模型调用和未完成的自动任务
	tx, txErr := s.DB.BeginLedgerTx(r.Context(), "", sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	if _, err := tx.Exec(r.Context(),
		`UPDATE user_settings
		    SET hide_amounts = ?, offline_enabled = ?, ai_enabled = ?, reminder_enabled = ?,
		        version = ?, updated_at = ?
		  WHERE user_id = ?`,
		in.HideAmounts, in.OfflineEnabled, in.AIEnabled, in.Notify,
		newVersion, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存个人偏好失败"))
		return
	}
	if !in.AIEnabled {
		if _, err := tx.Exec(r.Context(),
			`UPDATE plan_policies SET mode = 'paused', revoked_at = ?, version = version + 1
			  WHERE user_id = ? AND revoked_at IS NULL`,
			store.Now(), sess.UserID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "停用自动任务失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"timezone":        in.Timezone,
		"hide_amounts":    in.HideAmounts,
		"offline_enabled": in.OfflineEnabled,
		"ai_enabled":      in.AIEnabled,
		"notify":          in.Notify,
		"quiet_start":     in.QuietStart,
		"quiet_end":       in.QuietEnd,
		"version":         newVersion,
	})
}

func (s *Server) requestDeletion(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 停用连接，进入注销处理
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE connections SET state = 'revoked', revoked_at = ? WHERE user_id = ? AND state = 'active'`),
		store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "停用连接失败"))
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`),
		store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "注销处理失败"))
		return
	}
	writeJSON(w, http.StatusAccepted, ack(sess.UserID, "deletion_requested", 0))
}

// ack 是契约的 Ack 结构。
func ack(id, status string, version int64) map[string]any {
	return map[string]any{"id": id, "status": status, "version": version}
}
