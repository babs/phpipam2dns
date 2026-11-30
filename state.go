package main

import (
	"encoding/json"
	"os"
)

type State struct {
	filename      string
	MaxId         int      `json:"maxid"`
	Addresses     Snapshot `json:"addresses,omitempty"`
	writeRequired bool
}

func NewState(fname string) *State {
	s := State{
		filename: fname,
		MaxId:    0,
	}
	s.Load()
	return &s
}

func (s *State) Load() *State {
	data, _ := os.ReadFile(s.filename)
	json.Unmarshal(data, &s)
	return s
}

func (s *State) Save() {
	if !s.writeRequired {
		return
	}
	s.writeRequired = false
	jsonString, _ := json.Marshal(s)
	os.WriteFile(s.filename, jsonString, 0644)
}

func (s *State) SetMaxId(maxid int) *State {
	if s.MaxId != maxid {
		s.writeRequired = true
	}
	s.MaxId = maxid
	return s
}

// SetAddresses records the last reconciled snapshot so API deletes made while stopped are still seen.
func (s *State) SetAddresses(snap Snapshot) *State {
	if !s.Addresses.Equal(snap) {
		s.writeRequired = true
	}
	s.Addresses = snap
	return s
}
