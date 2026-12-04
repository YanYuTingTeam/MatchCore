// Command docgen builds the portable MatchCore reference; it is not used at runtime.
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed layout.tmpl endpoint.tmpl guides/*.html
var source embed.FS

type Field struct{ Name, Type, Rule, Text string }
type Problem struct {
	Status     int
	Code, Text string
}
type Sample struct{ Label, Language, Text string }
type Endpoint struct {
	ID, Title, Nav, Group, Method, Path, Summary, Caller, Behavior, Auth, AuthText string
	Query, Body, Output                                                            []Field
	Request, Response                                                              []Sample
	Specific                                                                       []Problem
	Failure                                                                        string
	Notes                                                                          []string
	Related                                                                        []string
	Source                                                                         string
}
type Link struct{ ID, Title, Nav, Group, Method, Path, Summary string }
type Group struct {
	Name  string
	Items []Link
}
type Heading struct{ ID, Title string }
type Page struct {
	Link
	Body       template.HTML
	Outline    []Heading
	Prev, Next *Link
}
type View struct {
	Page
	Groups    []Group
	Reference bool
	Keywords  map[string]string
}

const (
	guideGroup   = "使用指南"
	authGroup    = "服务鉴权"
	roomGroup    = "房间与房态"
	sessionGroup = "席位与玩家会话"
	legacyGroup  = "旧版匹配"
	publicGroup  = "公开入口"
	opsGroup     = "运维与实现"
)

var sectionOrder = []string{guideGroup, authGroup, roomGroup, sessionGroup, legacyGroup, publicGroup, opsGroup}
var tagRE = regexp.MustCompile(`<[^>]+>`)
var headingRE = regexp.MustCompile(`<h2 id="([^"]+)">(.*?)</h2>`)
var inlineRE = regexp.MustCompile("`([^`]+)`")

func inline(s string) template.HTML {
	return template.HTML(inlineRE.ReplaceAllString(html.EscapeString(s), "<code>$1</code>"))
}
func plain(s string) string { return html.UnescapeString(tagRE.ReplaceAllString(s, "")) }
func pretty(v any) string {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		panic(e)
	}
	return string(b)
}
func parsePart(name string) *template.Template {
	return template.Must(template.New(name).Funcs(template.FuncMap{"inline": inline}).ParseFS(source, name))
}
func render(t *template.Template, data any) string {
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		panic(err)
	}
	return b.String()
}
func get(name string) string {
	b, e := source.ReadFile(name)
	if e != nil {
		panic(e)
	}
	return string(b)
}
func link(id, title, group, summary string) Link {
	return Link{ID: id, Title: title, Nav: title, Group: group, Summary: summary}
}
func page(l Link, body string) Page {
	p := Page{Link: l, Body: template.HTML(body)}
	for _, m := range headingRE.FindAllStringSubmatch(body, -1) {
		p.Outline = append(p.Outline, Heading{m[1], plain(m[2])})
	}
	return p
}
func guide(id, title, group, summary string) Page {
	return page(link("guide-"+id, title, group, summary), get("guides/"+id+".html"))
}

// The index is useful without JavaScript, including for links into the earlier single-page edition.
func directory(eps []Endpoint) string {
	var b strings.Builder
	b.WriteString(`<div class="entrylinks"><a href="guide-deploy.html">部署第一个实例<span aria-hidden="true">→</span></a><a href="authorization.html">接入可信插件<span aria-hidden="true">→</span></a></div><p class="orientation">新插件先换取服务令牌，由大厅预留席位、子服确认入房。维护旧插件时，使用单独的静态 Bearer 和快照票据，不要混用两套协议。</p><h2 id="game-api">接口目录</h2>`)
	for _, group := range sectionOrder {
		if group == guideGroup || group == opsGroup {
			continue
		}
		fmt.Fprintf(&b, `<h3>%s</h3><ul class="directory">`, group)
		for _, e := range eps {
			if e.Group != group {
				continue
			}
			fmt.Fprintf(&b, `<li id="api-%s"><a href="%s.html"><span class="method %s">%s</span><span><code>%s</code><small>%s</small></span><span class="arrow" aria-hidden="true">↗</span></a></li>`, e.ID, e.ID, e.Method, e.Method, html.EscapeString(e.Path), html.EscapeString(e.Title))
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`<h2 id="guides">部署与运行指南</h2><ul class="guidelist">`)
	for _, g := range []struct{ id, title, old string }{{"start", "架构与启动顺序", "architecture"}, {"deploy", "构建、部署与探针", "deploy"}, {"config", "环境变量与默认值", "config"}, {"catalog", "房间目录与 YAML", "catalog"}, {"sessions", "从预留到离房", "sessions"}, {"legacy", "旧版采集与 Redis 协议", "legacy"}, {"errors", "错误与重试", "errors"}, {"ops", "验收、排障与回滚", "ops"}, {"source", "关键方法与验证入口", "source"}} {
		fmt.Fprintf(&b, `<li id="%s"><a href="guide-%s.html">%s →</a></li>`, g.old, g.id, g.title)
	}
	b.WriteString(`</ul><p id="auth"><a href="authorization.html">签名算法与授权示例 →</a></p>`)
	return b.String()
}

func build() map[string][]byte {
	eps := append(gameEndpoints(), otherEndpoints()...)
	detail, layout := parsePart("endpoint.tmpl"), parsePart("layout.tmpl")
	pages := []Page{page(link("index", "MatchCore 文档", guideGroup, "Minecraft 群组服匹配服务的部署指南与 HTTP 接口参考。"), directory(eps)), guide("start", "服务架构", guideGroup, "了解 MatchCore、代理和子服分别负责什么，以及两套协议如何启用。"), guide("deploy", "构建与部署", guideGroup, "从源码构建二进制，选择协议、提供依赖并启动第一个实例。"), guide("config", "配置参考", guideGroup, "按读取优先级、默认值、单位与范围核对 30 个配置键。"), guide("catalog", "房间目录", guideGroup, "从路径推导房间三元组，并把目录项映射到代理的真实子服。"), guide("sessions", "入房生命周期", guideGroup, "一次玩家操作，经过预留、转服、确认和离房四个阶段。")}
	for _, e := range eps {
		related := []Link{}
		for _, id := range e.Related {
			found := false
			for _, v := range eps {
				if v.ID == id {
					related = append(related, Link{ID: v.ID, Title: v.Title, Path: v.Path})
					found = true
					break
				}
			}
			if !found {
				panic("unknown related endpoint: " + id)
			}
		}
		data := struct {
			Endpoint
			RelatedLinks []Link
			Errors       []Problem
			ErrorJSON    string
		}{e, related, problems(e), errorExample(e)}
		pages = append(pages, page(Link{e.ID, e.Title, e.Nav, e.Group, e.Method, e.Path, e.Summary}, render(detail, data)))
	}
	pages = append(pages, guide("legacy", "旧版采集协议", opsGroup, "从 Redis Hash 或 Minecraft SLP 到有效快照，再到 60 秒玩家票据。"), guide("errors", "错误与重试策略", opsGroup, "按 HTTP 状态和协议判断：修正输入、刷新令牌，还是保留原操作重试。"), guide("ops", "上线与故障处置", opsGroup, "在隔离房间验收整条链路；区分基础设施故障与没有可用房间。"), guide("source", "源码与验证入口", opsGroup, "从路由追到实际持有状态的方法，并找到对应测试。"))
	var groups []Group
	for _, name := range sectionOrder {
		g := Group{Name: name}
		for _, p := range pages {
			if p.Group == name {
				g.Items = append(g.Items, p.Link)
			}
		}
		groups = append(groups, g)
	}
	keys := map[string]string{}
	for _, e := range eps {
		var terms []string
		for _, fields := range [][]Field{e.Query, e.Body, e.Output} {
			for _, f := range fields {
				terms = append(terms, f.Name)
			}
		}
		for _, x := range e.Specific {
			terms = append(terms, x.Code)
		}
		keys[e.ID] = strings.Join(terms, " ")
	}
	keys["authorization"] += " HMAC SHA256 X-MatchCore-Nonce X-MatchCore-Signature SECURITY_SECRET"
	keys["guide-config"] = strings.Join(regexp.MustCompile(`(?:MATCHCORE|REDIS|GAMES|DATABASE|SECURITY)_[A-Z_]+`).FindAllString(get("guides/config.html"), -1), " ")
	out := map[string][]byte{}
	for i, p := range pages {
		if i > 0 {
			p.Prev = &pages[i-1].Link
		}
		if i+1 < len(pages) {
			p.Next = &pages[i+1].Link
		}
		if _, ok := out[p.ID+".html"]; ok {
			panic("duplicate document: " + p.ID)
		}
		out[p.ID+".html"] = []byte(render(layout, View{p, groups, p.Method != "" || p.ID == "index", keys}))
	}
	return out
}
func main() {
	dir := flag.String("out", "public/docs", "destination directory")
	flag.Parse()
	if e := os.MkdirAll(*dir, 0755); e != nil {
		panic(e)
	}
	pages := build()
	for name, b := range pages {
		if e := os.WriteFile(filepath.Join(*dir, name), b, 0644); e != nil {
			panic(e)
		}
	}
	fmt.Printf("Generated %d static pages in %s\n", len(pages), *dir)
}
