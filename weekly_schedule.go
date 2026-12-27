package main

import (
	"errors"
	"time"
)

type weeklySchedule struct {
	Enabled bool           `json:"enabled" yaml:"enabled"`
	Windows []weeklyWindow `json:"windows" yaml:"windows"`
}

type weeklyWindow struct {
	Day  *time.Weekday `json:"day" yaml:"day"`
	From string        `json:"from" yaml:"from"`
	To   string        `json:"to" yaml:"to"`
}

func (s weeklySchedule) validate() error {
	if s.Enabled && len(s.Windows) == 0 {
		return errors.New("Pilih minimal satu hari untuk jadwal")
	}
	days := make(map[time.Weekday]bool)
	for _, window := range s.Windows {
		if window.Day == nil || *window.Day < time.Sunday || *window.Day > time.Saturday || days[*window.Day] {
			return errors.New("Pilih satu jadwal untuk setiap hari")
		}
		days[*window.Day] = true
		for _, value := range []string{window.From, window.To} {
			clock, err := time.Parse("15:04", value)
			if err != nil || clock.Format("15:04") != value {
				return errors.New("Isi jam mulai dan selesai yang valid")
			}
		}
		if window.From == window.To && window.From != "00:00" {
			return errors.New("Jam mulai dan selesai harus berbeda, atau keduanya 00:00 untuk sepanjang hari")
		}
	}
	return nil
}

func (s weeklySchedule) allows(now time.Time) bool {
	if !s.Enabled {
		return true
	}
	day, clock := now.Weekday(), now.Format("15:04")
	for _, window := range s.Windows {
		if window.Day == nil {
			continue
		}
		if *window.Day == day {
			switch {
			case window.From == window.To && window.From == "00:00":
				return true
			case window.From < window.To && clock >= window.From && clock < window.To:
				return true
			case window.From > window.To && clock >= window.From:
				return true
			}
		}
		if *window.Day == (day+6)%7 && window.From > window.To && clock < window.To {
			return true
		}
	}
	return false
}
