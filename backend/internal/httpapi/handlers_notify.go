package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 通知 ----

// listNotices 未读筛选覆盖临近还款、审批、导入和月度更新消息。
func (s *Server) listNotices(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	query := `SELECT id, book_id, kind, title, target_id, read_at, version, created_at
	            FROM notices WHERE owner_id = ?`
	args := []any{sess.UserID}
	if v := q.Get("unread"); v == "true" {
		query += ` AND read_at IS NULL`
	} else if v == "false" {
		query += ` AND read_at IS NOT NULL`
	}
	if v := q.Get("book_id"); v != "" {
		query += ` AND book_id = ?`
		args = append(args, v)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取通知失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	lastID := ""
	for rows.Next() {
		var id, kind, title string
		var bookID, targetID sql.NullString
		var readAt sql.NullTime
		var version int64
		var createdAt time.Time
		if err := rows.Scan(&id, &bookID, &kind, &title, &targetID, &readAt,
			&version, &createdAt); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取通知失败"))
			return
		}
		m := map[string]any{
			"id": id, "kind": kind, "title": title,
			"created_at": store.FormatTime(createdAt),
			"read":       readAt.Valid, "version": version,
		}
		if bookID.Valid {
			m["book_id"] = bookID.String
		}
		if targetID.Valid {
			m["target_id"] = targetID.String
		}
		items = append(items, m)
		lastID = id
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	out := map[string]any{"items": items}
	if hasMore && lastID != "" {
		digest := hashFilter(joinFilter([]string{q.Get("unread"), q.Get("book_id")}))
		out["next_cursor"] = encodeCursor("", digest, lastID)
	}
	writeJSON(w, http.StatusOK, out)
}

// readNotice 标记已读。已读不等于已还款、已审批或已存入。
func (s *Server) readNotice(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	noticeID := PathParam(r, "notice_id")
	var owner string
	var version int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, version FROM notices WHERE id = ?`), noticeID).
		Scan(&owner, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("通知不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("通知不存在"))
		return
	}
	// 幂等：重复标记不递增版本
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE notices SET read_at = COALESCE(read_at, ?)
		  WHERE id = ? AND owner_id = ?`),
		store.Now(), noticeID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "标记已读失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(noticeID, "read", version))
}

// ---- 同步 ----

// pullChanges 按递增序号拉取变更。
//
// 契约：0 为初始位置；next_after 是服务端已扫描位置，可能跨过本人无权查看的事件；
// 游标过旧需丢弃旧快照并按可见范围重读。
func (s *Server) pullChanges(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	raw := r.URL.Query().Get("after")
	if raw == "" {
		writeError(w, r, domain.ErrValidation("after 必填").
			WithField("after", "REQUIRED", "须给出起始序号，0 为初始位置"))
		return
	}
	after, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || after < 0 {
		writeError(w, r, domain.ErrValidation("after 须为非负整数").
			WithField("after", "FORMAT", "序号格式错误"))
		return
	}

	// 游标过旧：变更日志已被清理，需丢弃旧快照重读
	var minSeq sql.NullInt64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT MIN(seq) FROM change_log WHERE book_id = ?`), c.BookID).Scan(&minSeq)
	if minSeq.Valid && after > 0 && after < minSeq.Int64-1 {
		writeError(w, r, domain.NewError(domain.CodeCursorExpired,
			"游标过旧，请丢弃旧快照并按可见范围重读").
			WithField("after", "TOO_OLD", "游标早于变更日志起点"))
		return
	}

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT seq, subject, subject_id, action FROM change_log
		  WHERE book_id = ? AND seq > ?
		  ORDER BY seq ASC LIMIT ?`), c.BookID, after, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取变更失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	scanned := after
	for rows.Next() {
		var seq int64
		var subject, subjectID, action string
		if err := rows.Scan(&seq, &subject, &subjectID, &action); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取变更失败"))
			return
		}
		scanned = seq
		// 按可见范围裁剪：无权查看的事件只推进位置，不返回内容
		if !s.canSeeChange(r, c, sess.UserID, subject, subjectID) {
			continue
		}
		items = append(items, map[string]any{
			"seq": seq, "resource": subject, "resource_id": subjectID,
			"action": action, "version": int64(0),
		})
	}
	hasMore := false
	if scanned > after && len(items) <= limit {
		// 判断是否还有后续
		var n int
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COUNT(*) FROM change_log WHERE book_id = ? AND seq > ?`),
			c.BookID, scanned).Scan(&n)
		hasMore = n > 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "next_after": scanned, "has_more": hasMore,
	})
}

// canSeeChange 判断当前成员是否可见该变更。
//
// 契约：共同本不返回对方私账详情；私人来源的变更对另一方不可见。
func (s *Server) canSeeChange(r *http.Request, c service.Context, userID,
	subject, subjectID string) bool {

	// 个人本只看自己创建的资源
	if c.IsPersonal() {
		return s.ownsResource(r, c, userID, subject, subjectID)
	}
	// 共同本：私人来源一律不可见
	switch subject {
	case "private_link", "reservation", "private_entry":
		return s.ownsResource(r, c, userID, subject, subjectID)
	}
	// 共同可见资源：条目、账户、目标、结算、争议
	return true
}

// ownsResource 判断资源是否由本人创建。
func (s *Server) ownsResource(r *http.Request, c service.Context, userID,
	subject, subjectID string) bool {

	var owner sql.NullString
	var query string
	switch subject {
	case "entry":
		query = `SELECT created_by FROM entries WHERE book_id = ? AND id = ?`
	case "account":
		query = `SELECT created_by FROM accounts WHERE book_id = ? AND id = ?`
	case "goal":
		query = `SELECT created_by FROM goals WHERE book_id = ? AND id = ?`
	case "reservation":
		query = `SELECT owner_id FROM reservations WHERE book_id = ? AND id = ?`
	case "private_link":
		query = `SELECT owner_id FROM private_links WHERE book_id = ? AND id = ?`
	default:
		// 未识别的资源类型按保守处理：不可见
		return false
	}
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(query),
		c.BookID, subjectID).Scan(&owner); err != nil {
		return false
	}
	return owner.Valid && owner.String == userID
}

// queryRequest 仅查当前用户和账本的命令状态。
//
// 契约：状态不明仍复用原请求键，不重新生成扣款。
func (s *Server) queryRequest(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	key := PathParam(r, "key")
	var status, method, path string
	var statusCode sql.NullInt64
	var resultRef sql.NullString
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT status, status_code, result_ref, method, path FROM requests
		  WHERE actor_id = ? AND book_id = ? AND request_key = ?`),
		sess.UserID, c.BookID, key).
		Scan(&status, &statusCode, &resultRef, &method, &path)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, r, domain.ErrNotVisible("请求记录不存在"))
			return
		}
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取请求状态失败"))
		return
	}
	out := map[string]any{
		"state":        status,
		"operation_id": method + " " + path,
	}
	if statusCode.Valid {
		out["status_code"] = statusCode.Int64
	}
	if resultRef.Valid && resultRef.String != "" {
		out["resource_id"] = resultRef.String
	}
	writeJSON(w, http.StatusOK, out)
}
