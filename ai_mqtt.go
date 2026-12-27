package main

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type mqttSettings struct {
	Enabled  bool   `json:"enabled"`
	Broker   string `json:"broker"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Prefix   string `json:"prefix"`
}

func (s *mqttSettings) validate() error {
	s.Broker = strings.TrimSpace(s.Broker)
	s.Prefix = strings.Trim(strings.TrimSpace(s.Prefix), "/")
	if s.Prefix == "" {
		s.Prefix = "maxsi-nvr"
	}
	if len(s.Prefix) > 120 || strings.ContainsAny(s.Prefix, "+#\x00\r\n") {
		return errors.New("Prefix topic MQTT tidak valid")
	}
	if s.Broker == "" && !s.Enabled {
		return nil
	}
	broker, err := url.Parse(s.Broker)
	if err != nil || broker.Hostname() == "" || (broker.Scheme != "mqtt" && broker.Scheme != "mqtts") ||
		broker.User != nil || broker.Path != "" || broker.RawQuery != "" || broker.Fragment != "" {
		return errors.New("Gunakan alamat broker mqtt://host:1883 atau mqtts://host:8883")
	}
	return nil
}

func (s mqttSettings) client() mqtt.Client {
	broker, _ := url.Parse(s.Broker)
	opts := mqtt.NewClientOptions().
		SetClientID("maxsi-nvr-" + randomToken(5)).
		SetUsername(s.Username).SetPassword(s.Password).
		SetConnectTimeout(3 * time.Second).SetWriteTimeout(3 * time.Second).
		SetAutoReconnect(false).SetCleanSession(true)
	if broker.Scheme == "mqtts" {
		if broker.Port() == "" {
			broker.Host = net.JoinHostPort(broker.Hostname(), "8883")
		}
		broker.Scheme = "ssl"
		opts.SetTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: broker.Hostname()})
	} else {
		if broker.Port() == "" {
			broker.Host = net.JoinHostPort(broker.Hostname(), "1883")
		}
		broker.Scheme = "tcp"
	}
	opts.AddBroker(broker.String())
	return mqtt.NewClient(opts)
}

func (m *aiManager) publishEvents() {
	var client mqtt.Client
	var active mqttSettings
	var retry time.Time
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	disconnect := func() {
		if client != nil {
			client.Disconnect(100)
			client = nil
		}
	}
	defer disconnect()
	for {
		var event aiEvent
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
		case <-m.mqttWake:
		case event = <-m.events:
		}
		m.mu.Lock()
		settings, idle := m.settings.MQTT, m.settings.Paused || len(m.jobs) == 0
		m.mu.Unlock()
		if active != settings || !settings.Enabled || idle {
			disconnect()
			active, retry = settings, time.Time{}
			m.setMQTTStatus("")
		}
		if idle {
			continue
		}
		if event.ID == "" || event.source.Err() != nil || !settings.Enabled || time.Now().Before(retry) {
			continue
		}
		if client == nil || !client.IsConnected() {
			disconnect()
			client = settings.client()
			token := client.Connect()
			if !token.WaitTimeout(4*time.Second) || token.Error() != nil {
				disconnect()
				retry = time.Now().Add(15 * time.Second)
				m.setMQTTStatus("Broker belum terhubung")
				continue
			}
		}
		data, err := json.Marshal(event)
		if err != nil {
			continue
		}
		if event.source.Err() != nil {
			continue
		}
		token := client.Publish(settings.Prefix+"/"+event.Camera+"/detection", 1, false, data)
		if !token.WaitTimeout(4*time.Second) || token.Error() != nil {
			disconnect()
			retry = time.Now().Add(15 * time.Second)
			m.setMQTTStatus("Event belum terkirim")
		} else {
			m.setMQTTStatus("Event terakhir terkirim")
		}
	}
}

func (m *aiManager) setMQTTStatus(status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.settings.Paused {
		m.mqttStatus = status
	}
}
