// Package clientconfig persists desktop connection profiles in the user's config directory.
package clientconfig

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
)

type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Country    string `json:"country"`
	Connection string `json:"connection"`
	Endpoint   string `json:"endpoint"`
}

type Collection struct {
	Profiles []Profile `json:"profiles"`
	Selected string    `json:"selected"`
}

type Store struct {
	mu sync.Mutex
	// Locate is optional; the desktop enables it for automatic country detection.
	Locate func(context.Context, string) string
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("cannot locate saved configs")
	}
	return filepath.Join(dir, "morphnet", "configs.json"), nil
}

func read() (Collection, error) {
	c := Collection{Profiles: []Profile{}}
	path, err := configPath()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil || json.Unmarshal(data, &c) != nil {
		return Collection{}, errors.New("cannot read saved configs")
	}
	if c.Profiles == nil {
		c.Profiles = []Profile{}
	}
	return c, nil
}

func write(c Collection) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if secureDirectory(dir) != nil {
		return errors.New("cannot create saved config directory")
	}
	file, err := os.CreateTemp(dir, ".configs-*")
	if err != nil {
		return errors.New("cannot save configs")
	}
	defer os.Remove(file.Name())
	if err := secureFile(file.Name()); err != nil {
		file.Close()
		return errors.New("cannot protect saved configs")
	}
	data, err := json.Marshal(c)
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil || replaceConfig(file.Name(), path) != nil {
		return errors.New("cannot save configs")
	}
	return nil
}

func (s *Store) List() (Collection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return read()
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

func (s *Store) Save(name, country, value string) (Collection, error) {
	name, country, value = strings.TrimSpace(name), strings.ToUpper(strings.TrimSpace(country)), strings.TrimSpace(value)
	p, err := connection.Parse(value)
	if err != nil {
		return Collection{}, err
	}
	if name == "" {
		name = p.Endpoint
	}
	if len(name) > 100 || (country != "" && !countryCode.MatchString(country)) {
		return Collection{}, errors.New("use a config name up to 100 bytes and a two-letter country code")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := read()
	if err != nil {
		return Collection{}, err
	}
	id := rand.Text()
	index := len(c.Profiles)
	for i, old := range c.Profiles {
		if old.Connection == value {
			id, index = old.ID, i
			break
		}
	}
	profile := Profile{ID: id, Name: name, Country: country, Connection: value, Endpoint: p.Endpoint}
	if index == len(c.Profiles) {
		c.Profiles = append(c.Profiles, profile)
	} else {
		c.Profiles[index] = profile
	}
	c.Selected = id
	return c, write(c)
}

func (s *Store) Select(id string) (Collection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := read()
	if err != nil {
		return Collection{}, err
	}
	for _, p := range c.Profiles {
		if p.ID == id {
			c.Selected = id
			return c, write(c)
		}
	}
	return Collection{}, errors.New("saved config not found")
}

func (s *Store) Delete(id string) (Collection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := read()
	if err != nil {
		return Collection{}, err
	}
	for i, p := range c.Profiles {
		if p.ID == id {
			c.Profiles = append(c.Profiles[:i], c.Profiles[i+1:]...)
			if c.Selected == id {
				c.Selected = ""
				if len(c.Profiles) > 0 {
					c.Selected = c.Profiles[0].ID
				}
			}
			return c, write(c)
		}
	}
	return Collection{}, errors.New("saved config not found")
}

// Detect updates only the saved profile's country, keeping concurrent selection,
// additions and removals intact. Saving never waits for a network lookup.
func (s *Store) Detect(id string) (Collection, error) {
	c, err := s.List()
	if err != nil {
		return Collection{}, err
	}
	var endpoint string
	for _, p := range c.Profiles {
		if p.ID == id {
			endpoint = p.Endpoint
			break
		}
	}
	if endpoint == "" {
		return Collection{}, errors.New("saved config not found")
	}
	if s.Locate == nil {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	country := s.Locate(ctx, endpoint)
	if !countryCode.MatchString(country) {
		return s.List()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	c, err = read()
	if err != nil {
		return Collection{}, err
	}
	for i, p := range c.Profiles {
		if p.ID == id {
			c.Profiles[i].Country = country
			return c, write(c)
		}
	}
	return Collection{}, errors.New("saved config not found")
}
