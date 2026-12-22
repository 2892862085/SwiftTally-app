package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
	"github.com/lib/pq"
)

// 规划项独立于账务版本；只有用户另行确认记账才写 entries、改变预算或触发结算检查。
type calendarPreferences struct {
	Hidden        []string `json:"hidden"`
	Anniversaries []struct {
		Title string `json:"title"`
		Day   string `json:"day"`
		Lunar bool   `json:"lunar"`
	} `json:"anniversaries"`
}

type datePlan struct {
	Title  string `json:"title"`
	Day    string `json:"day"`
	Budget int64  `json:"budget_minor"`
	Place  string `json:"place"`
	Note   string `json:"note"`
	Wish   bool   `json:"wish"`
	Done   bool   `json:"done"`
	Memory string `json:"memory"`
}

// 修改未排期心愿的内容后，另一方需要重新表态。
func (d datePlan) changedIdea(old datePlan) bool {
	return d.Title != old.Title || d.Budget != old.Budget || d.Place != old.Place || d.Note != old.Note
}

type coolingItem struct {
	Title     string `json:"title"`
	Amount    int64  `json:"amount_minor"`
	Category  string `json:"category"`
	Until     string `json:"until"`
	Reason    string `json:"reason"`
	Dismissed bool   `json:"dismissed"`
}

type plannerItem struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Version  int64           `json:"version"`
	AuthorID string          `json:"author_id"`
	Data     json.RawMessage `json:"data"`
	Likes    pq.StringArray  `json:"likes"`
	Entries  json.RawMessage `json:"entries"`
}

func (s *Server) plannerAccess(r *http.Request, shared bool) (*service.ActiveSession, service.Context, *domain.AppError) {
	var sess *service.ActiveSession
	var c service.Context
	var issue *domain.AppError
	if r.Method == http.MethodGet {
		sess, issue = s.requireSession(r)
	} else {
		sess, issue = s.requireMutation(r)
	}
	if issue != nil {
		return nil, c, issue
	}
	c, issue = s.requireBook(r, sess)
	if issue != nil {
		return nil, c, issue
	}
	if shared != c.IsPair() || (!shared && c.Role != service.RoleOwner) {
		return nil, c, domain.ErrNotVisible("此规划不属于当前账本")
	}
	return sess, c, nil
}

func (s *Server) listPlanner(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	_, c, issue := s.plannerAccess(r, view == "calendar" || view == "wishes")
	if issue != nil {
		writeError(w, r, issue)
		return
	}
	monthText := r.URL.Query().Get("month")
	month, err := time.Parse("2006-01", monthText)
	if err != nil || month.Year() < 1000 {
		writeError(w, r, domain.ErrValidation("请指定有效月份"))
		return
	}
	args := []any{c.BookID}
	var filter string
	switch view {
	case "calendar":
		filter = `(p.kind='calendar' OR (p.kind='date' AND left(p.data->>'day',7)=$2))`
		args = append(args, monthText)
	case "wishes":
		filter = `p.kind='date' AND p.data->>'wish'='true'`
	case "salary":
		// 年度汇总只计算已保存的试算，另带上月，以便一月也能沿用去年十二月。
		filter = `p.kind='salary' AND (p.id BETWEEN $2 AND $3 OR p.id=$4)`
		year := "salary-" + monthText[:4]
		args = append(args, year+"-01", year+"-12", "salary-"+month.AddDate(0, -1, 0).Format("2006-01"))
	case "cooling":
		filter = `(p.kind='cool' OR (p.kind='salary' AND p.id=$2))`
		args = append(args, "salary-"+monthText)
	default:
		writeError(w, r, domain.ErrValidation("未知的规划视图"))
		return
	}
	// 只查关联的流水，不拉整本历史；每个原单用当前有效的退款与报销冲减。
	rows, err := s.DB.QueryContext(r.Context(), `SELECT p.id,p.kind,p.version,p.author_id,p.data,p.likes,
        COALESCE((SELECT json_agg(json_build_object('id',e.id,'occurred_at',v.occurred_at,
            'amount_minor',v.amount_minor,'net_minor',v.amount_minor-COALESCE((
                SELECT sum(cv.amount_minor) FROM entries child JOIN entry_revisions cv
                  ON (cv.book_id,cv.entry_id,cv.revision)=(child.book_id,child.id,child.current_version)
                WHERE child.book_id=e.book_id AND child.origin_id=e.id AND child.status='posted'
                  AND child.kind IN ('refund','reimbursement')),0)) ORDER BY v.occurred_at DESC, e.id)
            FROM planner_links l JOIN entries e ON (e.book_id,e.id)=(l.book_id,l.entry_id)
            JOIN entry_revisions v ON (v.book_id,v.entry_id,v.revision)=(e.book_id,e.id,e.current_version)
            WHERE l.book_id=p.book_id AND l.item_id=p.id AND e.status IN ('posted','disputed')), '[]'::json)
        FROM planner_items p WHERE p.book_id=$1 AND `+filter+` ORDER BY p.created_at DESC,p.id`, args...)
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	defer rows.Close()
	items := []plannerItem{}
	for rows.Next() {
		var p plannerItem
		if err := rows.Scan(&p.ID, &p.Kind, &p.Version, &p.AuthorID, &p.Data, &p.Likes, &p.Entries); err != nil {
			writeError(w, r, unavailable())
			return
		}
		items = append(items, p)
	}
	if rows.Err() != nil {
		writeError(w, r, unavailable())
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

var plannerKey = regexp.MustCompile(`^(calendar|salary-[1-9][0-9]{3}-(0[1-9]|1[0-2])|(cool|date)-[a-zA-Z0-9_-]{8,64})$`)

func planDay(day string) bool {
	date, err := time.Parse("2006-01-02", day)
	return err == nil && date.Year() >= 1000
}

func validPlanText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= limit
}

func decodePlanner(raw []byte, target any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return json.Valid(raw) && bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) && dec.Decode(target) == nil
}

// 专用输入模型，不允许客户端提交 author_id、likes、流水 ID 或计算结果。
func validatePlanner(id, kind string, raw, previous []byte, likes int, linked bool, today string) (any, *domain.AppError) {
	invalid := domain.ErrValidation("请检查规划内容、金额和日期")
	switch kind {
	case "calendar":
		var data calendarPreferences
		if !decodePlanner(raw, &data) || data.Hidden == nil || data.Anniversaries == nil ||
			len(data.Hidden) > 64 || len(data.Anniversaries) > 40 {
			return nil, invalid
		}
		for _, title := range data.Hidden {
			if !validPlanText(title, 24) {
				return nil, invalid
			}
		}
		for _, a := range data.Anniversaries {
			if !validPlanText(a.Title, 24) || !planDay(a.Day) ||
				(a.Lunar && (a.Day < "1901-01-01" || a.Day > "2100-12-31")) {
				return nil, invalid
			}
		}
		return data, nil
	case "salary":
		var data domain.SalarySheet
		if !decodePlanner(raw, &data) {
			return nil, invalid
		}
		month, err := time.Parse("2006-01", strings.TrimPrefix(id, "salary-"))
		if err != nil {
			return nil, invalid
		}
		if _, issue := data.Calculate(month); issue != nil {
			return nil, issue
		}
		return data, nil
	case "cool":
		var data coolingItem
		if linked {
			return nil, domain.NewError(domain.CodeDependencyConflict, "已购买，请到流水中更正")
		}
		if !decodePlanner(raw, &data) || !validPlanText(data.Title, 48) || !validPlanText(data.Category, 24) ||
			!planDay(data.Until) || utf8.RuneCountInString(data.Reason) > 300 ||
			data.Amount <= 0 || data.Amount > domain.MaxPlanAmount {
			return nil, invalid
		}
		return data, nil
	case "date":
		var data, old datePlan
		if !decodePlanner(raw, &data) || !validPlanText(data.Title, 48) ||
			utf8.RuneCountInString(data.Place) > 80 || utf8.RuneCountInString(data.Note) > 300 ||
			utf8.RuneCountInString(data.Memory) > 500 || data.Budget < 0 || data.Budget > domain.MaxPlanAmount ||
			(data.Day == "" && (!data.Wish || data.Done || linked)) || (data.Day != "" && !planDay(data.Day)) {
			return nil, invalid
		}
		if data.Done && data.Day > today {
			return nil, domain.ErrValidation("还没到约会日期，暂不能标记完成")
		}
		if previous != nil && (json.Unmarshal(previous, &old) != nil || old.Wish != data.Wish) {
			return nil, invalid
		}
		if data.Wish && data.Day != "" && likes < 2 {
			return nil, domain.ErrValidation("等两人都想去，再安排日期")
		}
		if data.Wish && old.Day == "" && data.Day != "" && data.changedIdea(old) {
			return nil, domain.ErrValidation("内容改动后，请先保存心愿并重新表态")
		}
		return data, nil
	}
	return nil, invalid
}

func (s *Server) changePlanner(w http.ResponseWriter, r *http.Request) {
	id := PathParam(r, "item_id")
	if !plannerKey.MatchString(id) {
		writeError(w, r, domain.ErrNotVisible("规划不存在"))
		return
	}
	kind, _, _ := strings.Cut(id, "-")
	sess, c, issue := s.plannerAccess(r, kind == "calendar" || kind == "date")
	if issue != nil {
		writeError(w, r, issue)
		return
	}
	v, issue := requireIfMatch(r)
	if issue != nil {
		writeError(w, r, issue)
		return
	}
	ctx := r.Context()
	raw := bodyBytes(r)
	tx, scope := s.beginVersionedChange(w, r, sess, c, raw)
	if tx == nil {
		return
	}
	defer tx.Rollback()
	var current int64
	var previous []byte
	var likes pq.StringArray
	var linked bool
	err := tx.QueryRow(ctx, `SELECT version,data,likes,EXISTS(
        SELECT 1 FROM planner_links l JOIN entries e ON e.book_id=l.book_id AND e.id=l.entry_id
        WHERE l.book_id=p.book_id AND l.item_id=p.id AND e.status<>'voided')
        FROM planner_items p WHERE book_id=? AND id=? FOR UPDATE`, c.BookID, id).Scan(&current, &previous, &likes, &linked)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, unavailable())
		return
	}
	if v != current {
		writeError(w, r, domain.ErrVersionConflict("内容已变化，请刷新后重新核对", current))
		return
	}

	action := "save"
	var next int64
	switch {
	case r.Method == http.MethodDelete:
		action = "delete"
		if current == 0 {
			writeError(w, r, domain.ErrNotVisible("规划已删除"))
			return
		}
		_, err = tx.Exec(ctx, `DELETE FROM planner_items WHERE book_id=? AND id=?`, c.BookID, id)
	case strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/like"):
		action = "like"
		var in struct {
			Liked *bool `json:"liked"`
		}
		var date datePlan
		if kind != "date" || json.Unmarshal(previous, &date) != nil || !date.Wish || date.Day != "" ||
			!decodePlanner(raw, &in) || in.Liked == nil {
			writeError(w, r, domain.ErrValidation("只能为待安排的约会心愿表态"))
			return
		}
		err = tx.QueryRow(ctx, `UPDATE planner_items SET version=nextval('planner_version_seq'),
            likes=CASE WHEN ? THEN array_append(array_remove(likes,?::text),?::text)
                       ELSE array_remove(likes,?::text) END WHERE book_id=? AND id=? RETURNING version`,
			*in.Liked, c.UserID, c.UserID, c.UserID, c.BookID, id).Scan(&next)
	default:
		data, issue := validatePlanner(id, kind, raw, previous, len(likes), linked, store.Now().In(c.Loc()).Format("2006-01-02"))
		if issue != nil {
			writeError(w, r, issue)
			return
		}
		payload, marshalErr := json.Marshal(data)
		if marshalErr != nil {
			writeError(w, r, unavailable())
			return
		}
		if current == 0 {
			likes = pq.StringArray{}
		}
		if d, ok := data.(datePlan); ok && d.Wish && d.Day == "" {
			var old datePlan
			if current == 0 || (json.Unmarshal(previous, &old) == nil && d.changedIdea(old)) {
				likes = pq.StringArray{c.UserID}
			}
		}
		err = tx.QueryRow(ctx, `INSERT INTO planner_items(book_id,id,kind,author_id,data,likes)
            VALUES (?,?,?,?,?::jsonb,?) ON CONFLICT (book_id,id) DO UPDATE
            SET data=excluded.data, likes=excluded.likes, version=excluded.version RETURNING version`,
			c.BookID, id, kind, c.UserID, string(payload), likes).Scan(&next)
	}
	receipt := map[string]any{"id": id, "version": next}
	response, _ := json.Marshal(receipt)
	if err != nil || tx.WriteAudit(ctx, "planner."+action, id, "ok", nil) != nil ||
		tx.FinishIdempotency(ctx, scope, http.StatusOK, response, id) != nil || tx.Commit() != nil {
		writeError(w, r, unavailable())
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
