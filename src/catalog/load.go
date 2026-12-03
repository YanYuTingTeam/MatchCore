package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
	"matchcore/internal/roomstate"
)

type description string

func (d *description) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		*d = description(node.Value)
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return errors.New("describe must be text or a list of lines")
	}
	var lines []string
	for _, v := range node.Content {
		if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			return errors.New("describe contains a non-text line")
		}
		lines = append(lines, v.Value)
	}
	*d = description(strings.Join(lines, "\n"))
	return nil
}

type spec struct {
	Name             string      `yaml:"name"`
	Describe         description `yaml:"describe"`
	Min              int         `yaml:"minplayer"`
	Max              int         `yaml:"maxplayer"`
	AllowAfterJoin   bool        `yaml:"allowAfterJoin"`
	RequireHeartbeat bool        `yaml:"requireHeartbeat"`
	Server           string      `yaml:"server"`
	Group            string      `yaml:"group"`
	Proxy            string      `yaml:"proxy"`
}

func Load(root, mode string) ([]roomstate.Definition, error) {
	if mode != "proxy" && mode != "default" {
		return nil, errors.New("unknown games path mode")
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("GAMES_DIR must be a directory")
	}
	var result []roomstate.Definition
	seen := make(map[[3]string]string)
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(path), ".yml") {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular room definition", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		room, err := readRoom(path, filepath.ToSlash(rel), mode)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		id := [3]string{room.Proxy, room.Group, room.Game}
		if prev, ok := seen[id]; ok {
			return fmt.Errorf("duplicate room identity in %s and %s", prev, rel)
		}
		seen[id] = rel
		result = append(result, room)
		return nil
	})
	return result, err
}

func readRoom(path, rel, mode string) (roomstate.Definition, error) {
	var room roomstate.Definition
	f, err := os.Open(path)
	if err != nil {
		return room, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return room, err
	}
	if len(data) > 64<<10 {
		return room, errors.New("room YAML exceeds 64 KiB")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var v spec
	if err := decoder.Decode(&v); err != nil {
		return room, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return room, errors.New("expected one YAML document")
	}
	parts := strings.Split(rel, "/")
	game := strings.TrimSuffix(parts[len(parts)-1], filepath.Ext(rel))
	dirs := parts[:len(parts)-1]
	proxy := "0"
	if mode == "proxy" {
		if len(dirs) > 0 {
			proxy, dirs = dirs[0], dirs[1:]
		} else if v.Proxy == "" || v.Proxy == "*auto*" {
			return room, errors.New("proxy path needs a top-level directory or explicit proxy")
		}
	}
	group := strings.Join(dirs, "/")
	if group == "" {
		group = "0"
	}
	if v.Group != "" && v.Group != "*auto*" {
		group = v.Group
	}
	if v.Proxy != "" && v.Proxy != "*auto*" {
		proxy = v.Proxy
	}
	for _, s := range []string{game, group, proxy, v.Name, v.Server} {
		if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\r\n\x00") {
			return room, errors.New("invalid room identity, name or server")
		}
	}
	if v.Min < 0 || v.Max < 1 || v.Max < v.Min {
		return room, errors.New("expected a positive maxplayer and 0 <= minplayer <= maxplayer")
	}
	return roomstate.Definition{Proxy: proxy, Group: group, Game: game, Name: v.Name, Server: v.Server, Describe: string(v.Describe), MinPlayer: v.Min, MaxPlayer: v.Max, AllowAfterJoin: v.AllowAfterJoin, RequireHeartbeat: v.RequireHeartbeat}, nil
}
