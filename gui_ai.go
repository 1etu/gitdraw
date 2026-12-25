//go:build gui

package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/1etu/gitdraw/ai"
	"github.com/1etu/gitdraw/core"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// injectUI loads the AI Studio panel (gui/ai.css + gui/ai.js) into the page.
// gui/index.html stays untouched, so merging upstream changes stays easy.
const injectUI = `(function () {
  if (window.__gitdrawAI) return;
  window.__gitdrawAI = true;
  var l = document.createElement('link');
  l.rel = 'stylesheet';
  l.href = 'ai.css';
  document.head.appendChild(l);
  var s = document.createElement('script');
  s.src = 'ai.js';
  document.body.appendChild(s);
  var u = document.createElement('script');
  u.src = 'update.js';
  document.body.appendChild(u);
})();`

func (a *App) domReady(ctx context.Context) {
	wailsruntime.WindowExecJS(ctx, injectUI)
}

// reply turns a value or an error into the string format the frontend expects:
// JSON on success, "error: ..." on failure.
func reply(v any, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "error: " + err.Error()
	}
	return string(b)
}

func (a *App) LoadAISettings() string {
	s, err := core.LoadSettings()
	return reply(s, err)
}

func (a *App) SaveAISettings(settingsJSON string) string {
	var s core.Settings
	if err := json.Unmarshal([]byte(settingsJSON), &s); err != nil {
		return "error: invalid settings"
	}
	return reply(map[string]bool{"ok": true}, core.SaveSettings(s))
}

// width is how many week columns the picture may use (the selected dates).
func (a *App) AIDrawArt(cfgJSON, prompt, feedback, previousJSON string, width int) string {
	var cfg ai.Config
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return "error: invalid AI settings"
	}
	var previous []string
	if previousJSON != "" {
		_ = json.Unmarshal([]byte(previousJSON), &previous)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	art, err := core.SuggestArt(ctx, cfg, prompt, feedback, previous, width)
	if err != nil {
		return "error: " + err.Error()
	}
	return reply(map[string]any{"rows": art.Rows, "cells": art.Cells()}, nil)
}

func (a *App) AIPreviewMessages(cfgJSON, bio, style, artNote string, count int) string {
	var cfg ai.Config
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return "error: invalid AI settings"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	msgs, err := core.SuggestMessages(ctx, cfg, bio, style, artNote, count)
	return reply(msgs, err)
}

func (a *App) ListRepoFiles(remoteURL string) string {
	info, err := core.RepoFiles(remoteURL)
	return reply(info, err)
}

// GenerateStudio appends the drawing to an empty or existing repository
// without rewriting history and without force-pushing.
func (a *App) GenerateStudio(reqJSON string) string {
	var req core.GenerateRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "error: invalid request"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	res, err := core.Generate(ctx, req)
	return reply(res, err)
}
