package main

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const metadataFilename = "state.json"
const metadataLimit = 32 << 20

type serviceState struct {
	Pending         *diskPlan              `json:",omitempty"`
	Trash           map[string]trashRecord `json:",omitempty"`
	Retired         map[string]bool        `json:",omitempty"`
	TransferVersion uint64                 `json:",omitempty"`
	Site            siteSettings           `json:",omitempty"`
	Audit           []auditEvent           `json:",omitempty"`
	Moving          *ownershipChange       `json:",omitempty"`
	Releases        map[string]map[string]releaseRecord
	Tokens          map[string]accessToken
	Repos           map[string]*repoPolicy
}

type releaseRecord struct {
	Tag, Commit, Title, Notes, Author, Date string
}

func (s *store) readState() (serviceState, error) {
	state, err := s.rawState()
	if err == nil && (state.Moving != nil || state.Pending != nil) {
		return serviceState{}, errors.New("incomplete transfer: restart to recover")
	}
	return state, err
}

func (s *store) rawState() (serviceState, error) {
	var state serviceState
	file, err := os.Open(filepath.Join(s.root, metadataFilename))
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, metadataLimit+1))
	if err != nil {
		return state, err
	}
	if len(data) > metadataLimit {
		return state, errors.New("service metadata exceeds storage limit")
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

func (s *store) changeState(edit func(*serviceState) error) error {
	s.metadata.Lock()
	defer s.metadata.Unlock()
	state, err := s.readState()
	if err != nil {
		return err
	}
	if err = edit(&state); err != nil {
		return err
	}
	return s.saveState(state)
}

func (s *store) saveState(state serviceState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > metadataLimit {
		return errors.New("service metadata exceeds storage limit")
	}

	out, err := os.CreateTemp(filepath.Join(s.root, "staging"), "state-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err = out.Write(data); err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(out.Name(), filepath.Join(s.root, metadataFilename))
}
