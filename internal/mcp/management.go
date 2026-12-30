package mcp

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// ServerInput 保留编辑时明确要求沿用的环境变量和请求头。
type ServerInput struct {
	OriginalName string       `json:"original_name,omitempty"`
	Name         string       `json:"name"`
	Transport    string       `json:"transport"`
	Command      string       `json:"command,omitempty"`
	Args         []string     `json:"args,omitempty"`
	URL          string       `json:"url,omitempty"`
	Env          []secretPair `json:"env,omitempty"`
	Headers      []secretPair `json:"headers,omitempty"`
	KeepEnv      []string     `json:"keep_env,omitempty"`
	KeepHeaders  []string     `json:"keep_headers,omitempty"`
}

// mergeSecrets 提交的新值优先，保留列表只补充尚未指定的字段。
func mergeSecrets(input, previous []secretPair, keep []string) []secretPair {
	old := make(map[string]string, len(previous))
	for _, pair := range previous {
		old[pair.Name] = pair.Value
	}
	var pairs []secretPair
	for _, pair := range input {
		pair.Name = strings.TrimSpace(pair.Name)
		if pair.Name != "" {
			pairs = append(pairs, pair)
			delete(old, pair.Name)
		}
	}
	for _, key := range keep {
		if value, ok := old[key]; ok {
			pairs = append(pairs, secretPair{Name: key, Value: value})
			delete(old, key)
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Name < pairs[j].Name })
	return pairs
}

// server 按完整的新配置校验传输与凭据，创建时传入空的旧配置。
func (input ServerInput) server(previous Server) (Server, error) {
	server := Server{Name: strings.TrimSpace(input.Name), Transport: strings.TrimSpace(input.Transport), Command: strings.TrimSpace(input.Command), URL: strings.TrimSpace(input.URL), Args: slices.Clone(input.Args),
		Env: mergeSecrets(input.Env, previous.Env, input.KeepEnv), Headers: mergeSecrets(input.Headers, previous.Headers, input.KeepHeaders)}
	return server, validateMCPServer(server)
}

func peerIndex(peers []*Peer, name string) int {
	return slices.IndexFunc(peers, func(p *Peer) bool { return p.Config.Name == name })
}

// Add 校验整个批次后一次发布，按输入顺序通知新增连接。
func (a *Connections) Add(ctx context.Context, inputs []ServerInput) error {
	added := make([]*Peer, 0, len(inputs))
	err := a.edit(ctx, func(peers []*Peer) ([]*Peer, error) {
		names := make(map[string]bool, len(peers)+len(inputs))
		for _, peer := range peers {
			names[peer.Config.Name] = true
		}
		for _, input := range inputs {
			server, err := input.server(Server{})
			if err != nil {
				return nil, err
			}
			if names[server.Name] {
				return nil, errcode.AlreadyExists.New("duplicate MCP server name: " + server.Name)
			}
			names[server.Name] = true
			peer := newMCPPeer(server)
			added = append(added, peer)
			peers = append(peers, peer)
		}
		return peers, nil
	})
	if err == nil {
		a.Changed(ctx, added)
	}
	return err
}

// Remove 发布后先通知目录移除，再关闭旧连接。
func (a *Connections) Remove(ctx context.Context, name string) error {
	var old *Peer
	err := a.edit(ctx, func(peers []*Peer) ([]*Peer, error) {
		i := peerIndex(peers, name)
		if i < 0 {
			return nil, errcode.NotFound.New("unknown MCP server")
		}
		old = peers[i]
		return slices.Delete(peers, i, i+1), nil
	})
	if err != nil {
		return err
	}
	a.Changed(ctx, nil)
	return closeObsolete(old)
}

// Replace 在同一次管理操作内继承秘密字段并更名。回收失败仍通知新连接。
func (a *Connections) Replace(ctx context.Context, input ServerInput) (ServerStatus, error) {
	// 1. 锁内查找原连接，检查重名后替换。
	name := strings.TrimSpace(input.Name)
	original := strings.TrimSpace(input.OriginalName)
	if original == "" {
		original = name
	}
	var old, replacement *Peer
	err := a.edit(ctx, func(peers []*Peer) ([]*Peer, error) {
		i := peerIndex(peers, original)
		if i < 0 {
			return nil, errcode.NotFound.New("unknown MCP server")
		}
		if name != original && peerIndex(peers, name) >= 0 {
			return nil, errcode.AlreadyExists.New("duplicate MCP server name: " + name)
		}
		old = peers[i]
		server, err := input.server(old.Config)
		if err != nil {
			return nil, err
		}
		replacement = newMCPPeer(server)
		peers[i] = replacement
		return peers, nil
	})
	if err != nil {
		return ServerStatus{}, err
	}

	// 2. 先移除旧工具，关闭完成后再发现替代连接的工具。
	a.Changed(ctx, nil)
	err = closeObsolete(old)
	a.Changed(ctx, []*Peer{replacement})
	if err != nil {
		return ServerStatus{}, err
	}
	return replacement.status(ctx)
}
