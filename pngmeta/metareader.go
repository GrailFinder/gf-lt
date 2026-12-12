package pngmeta

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"gf-lt/models"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	embType     = "tEXt"
	cKey        = "chara"
	IEND        = "IEND"
	header      = "\x89PNG\r\n\x1a\n"
	writeHeader = "\x89\x50\x4E\x47\x0D\x0A\x1A\x0A"
)

type PngEmbed struct {
	Key   string
	Value string
}

func (c PngEmbed) GetDecodedValue() (*models.CharCardSpec, error) {
	data, err := base64.StdEncoding.DecodeString(c.Value)
	if err != nil {
		return nil, err
	}
	card := &models.CharCardSpec{}
	if err := json.Unmarshal(data, &card); err != nil {
		return nil, err
	}
	specWrap := &models.Spec2Wrapper{}
	if card.Name == "" {
		if err := json.Unmarshal(data, &specWrap); err != nil {
			return nil, err
		}
		return &specWrap.Data, nil
	}
	return card, nil
}

func extractChar(fname string) (*PngEmbed, error) {
	data, err := os.ReadFile(fname)
	if err != nil {
		return nil, err
	}
	reader := bytes.NewReader(data)
	pr, err := NewPNGStepReader(reader)
	if err != nil {
		return nil, err
	}
	for {
		step, err := pr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
		}
		if step.Type() != embType {
			if _, err := io.Copy(io.Discard, step); err != nil {
				return nil, err
			}
		} else {
			buf, err := io.ReadAll(step)
			if err != nil {
				return nil, err
			}
			dataInstep := string(buf)
			values := strings.Split(dataInstep, "\x00")
			if len(values) == 2 {
				return &PngEmbed{Key: values[0], Value: values[1]}, nil
			}
		}
		if err := step.Close(); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("failed to find embedded char in png: " + fname)
}

func ReadCard(fname, uname string) (*models.CharCard, error) {
	pe, err := extractChar(fname)
	if err != nil {
		return nil, err
	}
	charSpec, err := pe.GetDecodedValue()
	if err != nil {
		return nil, err
	}
	if charSpec.Name == "" {
		return nil, fmt.Errorf("failed to find role; fname %s", fname)
	}
	return charSpec.Simplify(uname, fname), nil
}

// ReadCardJson loads a plain JSON card file.
//
// The "filepath" recorded inside the card is treated as a legacy hint only: it
// is frequently relative to the directory the card was written in (e.g.
// "sysprompts/foo.json"), or names a stale copy, so anything that touches the
// card afterwards - rewriting it, showing its image, reloading it - must use
// the path the card was actually read from. Resolving the recorded path
// instead against the process CWD is what made cards loaded from SysDir fail
// with "no such file or directory" when gf-lt ran outside the card's old
// origin directory (or silently hit a different copy of the same card).
//
// The ID, however, is still derived from the recorded path when there is one,
// because stored chats reference cards by ID: keeping the derivation stable
// keeps existing chats attached to their card.
func ReadCardJson(fname, uname string) (*models.CharCard, error) {
	data, err := os.ReadFile(fname)
	if err != nil {
		return nil, err
	}
	card := models.CharCard{}
	if err := json.Unmarshal(data, &card); err != nil {
		return nil, err
	}
	if card.ID == "" {
		pathForID := card.FilePath
		if pathForID == "" {
			pathForID = fname
		}
		card.ID = models.ComputeCardID(card.Role, pathForID)
	}
	if abs, err := filepath.Abs(fname); err == nil {
		fname = abs
	}
	card.FilePath = fname
	card.FirstMsg = strings.ReplaceAll(strings.ReplaceAll(card.FirstMsg, "{{char}}", card.Role), "{{user}}", uname)
	card.SysPrompt = strings.ReplaceAll(strings.ReplaceAll(card.SysPrompt, "{{char}}", card.Role), "{{user}}", uname)
	return &card, nil
}

// ReadCardFile loads a card from fname, choosing the reader by extension: PNG
// cards carry the spec in a tEXt chunk, JSON cards are plain files. Callers
// holding a card path should use this instead of trying one format first and
// falling back to the other, which logs a bogus error for every JSON card.
func ReadCardFile(fname, uname string) (*models.CharCard, error) {
	if strings.EqualFold(filepath.Ext(fname), ".json") {
		return ReadCardJson(fname, uname)
	}
	return ReadCard(fname, uname)
}

func ReadDirCards(dirname, uname string, log *slog.Logger) ([]*models.CharCard, error) {
	files, err := os.ReadDir(dirname)
	if err != nil {
		return nil, err
	}
	resp := []*models.CharCard{}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		if strings.HasSuffix(f.Name(), ".png") {
			fpath := path.Join(dirname, f.Name())
			cc, err := ReadCard(fpath, uname)
			if err != nil {
				log.Warn("failed to load card", "error", err, "card", fpath)
				continue
			}
			resp = append(resp, cc)
		}
		if strings.HasSuffix(f.Name(), ".json") {
			fpath := path.Join(dirname, f.Name())
			cc, err := ReadCardJson(fpath, uname)
			if err != nil {
				log.Warn("failed to load card", "error", err, "card", fpath)
				continue
			}
			resp = append(resp, cc)
		}
	}
	return resp, nil
}
