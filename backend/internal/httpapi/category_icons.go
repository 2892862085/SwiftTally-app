package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
	"image/png"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var iconNames = []string{"paw", "meal", "coffee", "house", "cart", "bag", "bus", "train", "travel", "game", "gift", "health", "book", "wallet", "bank", "card", "money", "bolt", "wifi", "box", "heart", "flower", "star", "music"}
var pathData = regexp.MustCompile("^[Mm][MmZzLlHhVvCcSsQqTtAaEe0-9.,+[:space:]-]+$")
var paint = regexp.MustCompile("^(#[a-fA-F0-9]{3,8}|none|currentColor)$")
var sizeAttr = regexp.MustCompile("^[0-9. ]{1,80}$")

func validateIcon(icon string) *domain.AppError {
	if icon == "" || slices.Contains(iconNames, strings.TrimPrefix(icon, "builtin:")) && strings.HasPrefix(icon, "builtin:") {
		return nil
	}
	if len(icon) > 350000 {
		return invalid("图标过大，请压缩后重试")
	}
	if data, ok := strings.CutPrefix(icon, "data:image/png;base64,"); ok {
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(b) > 256*1024 {
			return invalid("请选择 256 KB 以内的 PNG")
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width > 1024 || cfg.Height > 1024 {
			return invalid("请选择不大于 1024 × 1024 的 PNG")
		}
		if _, err = png.Decode(bytes.NewReader(b)); err != nil {
			return invalid("PNG 文件损坏")
		}
		return nil
	}
	bad := invalid("仅支持内置图标、PNG 和仅含 path 的彩色 iconfont SVG")
	raw, ok := strings.CutPrefix(icon, "svg:")
	if !ok || len(raw) > 65536 {
		return bad
	}
	d := xml.NewDecoder(strings.NewReader(raw))
	depth, paths := 0, 0
	root := false
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return bad
		}
		switch node := t.(type) {
		case xml.StartElement:
			if node.Name.Space != "" && node.Name.Space != "http://www.w3.org/2000/svg" {
				return bad
			}
			if depth == 0 && !root && node.Name.Local == "svg" {
				root = true
			} else if depth == 1 && node.Name.Local == "path" {
				paths++
			} else {
				return bad
			}
			depth++
			hasD := false
			for _, a := range node.Attr {
				if a.Name.Space != "" {
					return bad
				}
				switch a.Name.Local {
				case "xmlns":
					if a.Value != "http://www.w3.org/2000/svg" {
						return bad
					}
				case "t", "p-id", "width", "height", "viewBox", "version", "opacity", "fill-opacity":
					if !sizeAttr.MatchString(a.Value) {
						return bad
					}
				case "class":
					if a.Value != "icon" {
						return bad
					}
				case "fill":
					if !paint.MatchString(a.Value) {
						return bad
					}
				case "d":
					if depth != 2 || !pathData.MatchString(strings.TrimSpace(a.Value)) {
						return bad
					}
					hasD = true
				default:
					return bad
				}
			}
			if depth == 2 && !hasD {
				return bad
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if len(bytes.TrimSpace(node)) > 0 {
				return bad
			}
		default:
			return bad
		}
	}
	if !root || paths == 0 || depth != 0 {
		return bad
	}
	return nil
}
func (s *Server) importCategories(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	c, e := s.requireBook(r, u)
	if e != nil {
		return nil, e
	}
	var in struct {
		Items []struct{ Name, Kind, Icon string }
	}
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<20))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || len(in.Items) < 1 || len(in.Items) > 500 {
		return nil, invalid("请选择 1 到 500 个分类，文件不超过 16 MB")
	}
	seen := map[string]bool{}
	for i, item := range in.Items {
		name := strings.TrimSpace(item.Name)
		key := item.Kind + ":" + service.NormalizeCategoryName(name)
		if !validName(name) || seen[key] || (item.Kind != "income" && item.Kind != "expense") {
			return nil, invalid("第 " + itoa(i+1) + " 个分类名称、类型无效或重复")
		}
		seen[key] = true
		if e = validateIcon(item.Icon); e != nil {
			return nil, e
		}
	}
	ctx := r.Context()
	tx, err := s.DB.BeginLedgerTx(ctx, c.BookID, u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	defer tx.Rollback()
	for _, it := range in.Items {
		name := strings.TrimSpace(it.Name)
		if it.Icon == "" {
			it.Icon = "builtin:paw"
		}
		_, err = tx.Exec(ctx, `INSERT INTO categories(id,book_id,kind,name,normalized_name,icon,created_by) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(book_id,kind,parent_key,normalized_name) DO UPDATE SET icon=excluded.icon,automatic=false,archived_at=null,version=categories.version+1`, store.NewID("cat"), c.BookID, it.Kind, name, service.NormalizeCategoryName(name), it.Icon, u.UserID)
		if err != nil {
			return nil, unavailable()
		}
	}
	if tx.Commit() != nil {
		return nil, unavailable()
	}
	return result{"count": len(in.Items)}, nil
}
