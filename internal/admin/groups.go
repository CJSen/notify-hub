package admin

import (
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/model"
	"notifyhub/internal/store"
)

type memberView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
	Status  string `json:"status"`
}

type groupView struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Members      []memberView `json:"members"`
	Total        int          `json:"total"`
	EnabledCount int          `json:"enabled_count"`
	Health       string       `json:"health"` // ok / warn / none
	CreatedAt    int64        `json:"created_at"`
}

func (s *Server) groupViews(r *http.Request) ([]groupView, error) {
	ctx := r.Context()
	groups, err := s.st.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	chans, err := s.st.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]model.Channel, len(chans))
	for _, c := range chans {
		byID[c.ID] = c
	}
	out := make([]groupView, 0, len(groups))
	for _, g := range groups {
		v := groupView{ID: g.ID, Name: g.Name, Description: g.Description, CreatedAt: g.CreatedAt,
			Members: []memberView{}}
		bad := 0
		for _, cid := range g.MemberIDs {
			c, ok := byID[cid]
			if !ok {
				continue
			}
			st := channelStatus(c)
			v.Members = append(v.Members, memberView{ID: c.ID, Name: c.Name, Type: c.Type,
				Enabled: c.Enabled, Status: st})
			v.Total++
			if c.Enabled {
				v.EnabledCount++
				// 只有真实失败才算异常；从未投递过（inactive）不计入告警。
				if st == "error" {
					bad++
				}
			}
		}
		switch {
		case v.EnabledCount == 0:
			v.Health = "none"
		case bad > 0:
			v.Health = "warn"
		default:
			v.Health = "ok"
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) handleGroupList(w http.ResponseWriter, r *http.Request, _ store.Session) {
	out, err := s.groupViews(r)
	if err != nil {
		s.fail(w, 500, "读取分组失败")
		return
	}
	s.ok(w, map[string]any{"groups": out})
}

type groupReq struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	MemberIDs   []string `json:"member_ids"`
}

func (s *Server) handleGroupCreate(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	var b groupReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	if !validName(b.Name) {
		s.fail(w, 400, "组名为 1–64 字符，仅允许字母、数字、汉字、- 和 _")
		return
	}
	id, err := s.st.CreateGroup(ctx, b.Name, strings.TrimSpace(b.Description))
	if errors.Is(err, store.ErrNameTaken) {
		s.nameTaken(w, r, b.Name)
		return
	}
	if err != nil {
		s.fail(w, 500, "创建分组失败")
		return
	}
	if err := s.st.SetGroupMembers(ctx, id, b.MemberIDs); err != nil {
		s.fail(w, 400, "成员通道不存在")
		return
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "group.create", "group", id, "", b.Name, r)
	s.ok(w, map[string]any{"id": id})
}

func (s *Server) handleGroupUpdate(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	id := r.PathValue("id")
	old, err := s.st.GetGroup(ctx, id)
	if err != nil {
		s.fail(w, 404, "分组不存在")
		return
	}
	var b groupReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	if !validName(b.Name) {
		s.fail(w, 400, "组名为 1–64 字符，仅允许字母、数字、汉字、- 和 _")
		return
	}
	if err := s.st.UpdateGroup(ctx, id, b.Name, strings.TrimSpace(b.Description)); err != nil {
		if errors.Is(err, store.ErrNameTaken) {
			s.nameTaken(w, r, b.Name)
			return
		}
		s.fail(w, 500, "保存分组失败")
		return
	}
	if err := s.st.SetGroupMembers(ctx, id, b.MemberIDs); err != nil {
		s.fail(w, 400, "成员通道不存在")
		return
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "group.update", "group", id, old.Name, b.Name, r)
	s.ok(w, map[string]any{"id": id})
}

func (s *Server) handleGroupDelete(w http.ResponseWriter, r *http.Request, _ store.Session) {
	ctx := r.Context()
	id := r.PathValue("id")
	g, err := s.st.GetGroup(ctx, id)
	if err != nil {
		s.fail(w, 404, "分组不存在")
		return
	}
	if err := s.st.DeleteGroup(ctx, id); err != nil {
		s.fail(w, 500, "删除分组失败")
		return
	}
	_ = s.eng.Reload(ctx)
	s.audit(ctx, "webui", "group.delete", "group", id, g.Name, "", r)
	s.ok(w, map[string]any{"ok": true})
}
