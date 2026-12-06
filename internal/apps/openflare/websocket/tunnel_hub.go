// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package websocket

import (
	"net/http"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/gin-gonic/gin"
)

const disconnectFlushGrace = 50 * time.Millisecond

type connectorClient struct {
	wsClientCore
	tunnelID uint
}

type tunnelConnectorHub struct {
	mu       sync.RWMutex
	clients  map[string]*connectorClient
	byTunnel map[uint]map[string]*connectorClient
}

var (
	defaultTunnelConnectorHub = &tunnelConnectorHub{
		clients:  make(map[string]*connectorClient),
		byTunnel: make(map[uint]map[string]*connectorClient),
	}
)

// ServeConnector upgrades an openflared connector WebSocket connection and registers it under tunnelID.
func ServeConnector(c *gin.Context, tunnelID uint, connectorID string) {
	if tunnelID == 0 || connectorID == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	client := &connectorClient{
		wsClientCore: wsClientCore{
			nodeID: connectorID,
			conn:   conn,
			send:   make(chan Message, wsChannelBuf),
			done:   make(chan struct{}),
		},
		tunnelID: tunnelID,
	}
	defaultTunnelConnectorHub.register(client)
	defer defaultTunnelConnectorHub.unregister(client)
	defer client.close()

	go client.writePump()
	client.readPump()
}

func (h *tunnelConnectorHub) register(client *connectorClient) {
	h.mu.Lock()
	previous := h.clients[client.nodeID]
	if previous != nil && previous != client {
		h.removeFromTunnelLocked(previous)
	}
	h.clients[client.nodeID] = client
	group := h.byTunnel[client.tunnelID]
	if group == nil {
		group = make(map[string]*connectorClient)
		h.byTunnel[client.tunnelID] = group
	}
	group[client.nodeID] = client
	h.mu.Unlock()

	if previous != nil && previous != client {
		previous.close()
	}
}

func (h *tunnelConnectorHub) unregister(client *connectorClient) {
	h.mu.Lock()
	if h.clients[client.nodeID] == client {
		delete(h.clients, client.nodeID)
		h.removeFromTunnelLocked(client)
	}
	h.mu.Unlock()
}

func (h *tunnelConnectorHub) removeFromTunnelLocked(client *connectorClient) {
	group := h.byTunnel[client.tunnelID]
	if group == nil {
		return
	}
	if group[client.nodeID] == client {
		delete(group, client.nodeID)
	}
	if len(group) == 0 {
		delete(h.byTunnel, client.tunnelID)
	}
}

// IsConnectorConnected reports whether a specific connector replica has an active control WebSocket.
func IsConnectorConnected(connectorID string) bool {
	defaultTunnelConnectorHub.mu.RLock()
	client := defaultTunnelConnectorHub.clients[connectorID]
	defaultTunnelConnectorHub.mu.RUnlock()
	return client != nil
}

// SendConnectorMessage enqueues a WebSocket message to a specific connector replica.
func SendConnectorMessage(connectorID string, message Message) bool {
	defaultTunnelConnectorHub.mu.RLock()
	client := defaultTunnelConnectorHub.clients[connectorID]
	defaultTunnelConnectorHub.mu.RUnlock()
	if client == nil {
		return false
	}
	return client.enqueue(message)
}

func wakeTunnelConnectors(tunnelID uint) {
	defaultTunnelConnectorHub.mu.RLock()
	group := defaultTunnelConnectorHub.byTunnel[tunnelID]
	clients := make([]*connectorClient, 0, len(group))
	for _, client := range group {
		clients = append(clients, client)
	}
	defaultTunnelConnectorHub.mu.RUnlock()

	msg := Message{Type: protocol.TunnelWSMessageTypeConfigChanged}
	for _, client := range clients {
		client.enqueue(msg)
	}
}

func wakeAllConnectors() {
	defaultTunnelConnectorHub.mu.RLock()
	clients := make([]*connectorClient, 0, len(defaultTunnelConnectorHub.clients))
	for _, client := range defaultTunnelConnectorHub.clients {
		clients = append(clients, client)
	}
	defaultTunnelConnectorHub.mu.RUnlock()

	msg := Message{Type: protocol.TunnelWSMessageTypeConfigChanged}
	for _, client := range clients {
		client.enqueue(msg)
	}
}

func disconnectLocalConnector(connectorID, reason string, revoked bool) bool {
	defaultTunnelConnectorHub.mu.Lock()
	client := defaultTunnelConnectorHub.clients[connectorID]
	if client != nil {
		delete(defaultTunnelConnectorHub.clients, connectorID)
		defaultTunnelConnectorHub.removeFromTunnelLocked(client)
	}
	defaultTunnelConnectorHub.mu.Unlock()
	if client == nil {
		return false
	}
	closeConnectorWithNotice(client, reason, revoked)
	return true
}

func disconnectLocalTunnelConnectors(tunnelID uint, reason string) int {
	defaultTunnelConnectorHub.mu.Lock()
	group := defaultTunnelConnectorHub.byTunnel[tunnelID]
	clients := make([]*connectorClient, 0, len(group))
	for id, client := range group {
		clients = append(clients, client)
		delete(defaultTunnelConnectorHub.clients, id)
	}
	delete(defaultTunnelConnectorHub.byTunnel, tunnelID)
	defaultTunnelConnectorHub.mu.Unlock()

	for _, client := range clients {
		closeConnectorWithNotice(client, reason, false)
	}
	return len(clients)
}

func closeConnectorWithNotice(client *connectorClient, reason string, revoked bool) {
	msgType := protocol.WSMessageTypeQuarantined
	if revoked {
		msgType = protocol.TunnelWSMessageTypeRevoked
	}
	client.enqueue(Message{
		Type:    msgType,
		Payload: map[string]string{"reason": reason},
	})
	go func() {
		time.Sleep(disconnectFlushGrace)
		client.close()
	}()
}

func (c *connectorClient) readPump() {
	runReadPump(c.nodeID, c.conn, c.close, "tunnel connector ws", func(id string) bool {
		return SendConnectorMessage(id, Message{Type: messageTypePong})
	}, messageTypePong)
}

func (c *connectorClient) writePump() {
	runWritePump(c.nodeID, c.conn, c.done, c.send, c.close, "tunnel connector ws")
}
