// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const dnsSimulateTimeout = 5 * time.Second

var (
	// ErrNoDNSInstanceConnected reports that no online openflare-dns instance holds an active control WebSocket.
	ErrNoDNSInstanceConnected = errors.New("no online openflare-dns instance is connected")
	// ErrDNSSimulateTimeout reports that the selected openflare-dns instance did not respond to simulation in time.
	ErrDNSSimulateTimeout = errors.New("openflare-dns simulation request timed out")
	// ErrDNSSimulateDisconnected reports that the selected openflare-dns instance disconnected mid-simulation.
	ErrDNSSimulateDisconnected = errors.New("openflare-dns instance disconnected before responding")
)

type dnsInstanceClient struct {
	supportsAliases bool
	wsClientCore
	pendingMu   sync.Mutex
	pendingSims map[string]chan *protocol.DNSSimulateResponsePayload
}

type dnsInstanceHub struct {
	mu      sync.RWMutex
	clients map[string]*dnsInstanceClient
}

var defaultDNSInstanceHub = &dnsInstanceHub{
	clients: make(map[string]*dnsInstanceClient),
}

// ServeDNSInstance upgrades an openflare-dns WebSocket connection and pumps snapshot wake notifications and simulation RPCs.
func ServeDNSInstance(c *gin.Context, instanceID string) {
	if instanceID == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	client := &dnsInstanceClient{
		supportsAliases: SupportsDNSAliases(c),
		wsClientCore: wsClientCore{
			nodeID: instanceID,
			conn:   conn,
			send:   make(chan Message, wsChannelBuf),
			done:   make(chan struct{}),
		},
		pendingSims: make(map[string]chan *protocol.DNSSimulateResponsePayload),
	}
	defaultDNSInstanceHub.register(client)
	defer defaultDNSInstanceHub.unregister(client)
	defer client.close()

	go client.writePump()
	client.readPump()
}

func (h *dnsInstanceHub) register(client *dnsInstanceClient) {
	h.mu.Lock()
	previous := h.clients[client.nodeID]
	h.clients[client.nodeID] = client
	h.mu.Unlock()
	if previous != nil && previous != client {
		previous.close()
	}
}

func (h *dnsInstanceHub) unregister(client *dnsInstanceClient) {
	h.mu.Lock()
	if h.clients[client.nodeID] == client {
		delete(h.clients, client.nodeID)
	}
	h.mu.Unlock()
	client.failPendingSims()
}

// IsDNSInstanceConnected reports whether the SmartDNS instance holds an active control WebSocket.
func IsDNSInstanceConnected(instanceID string) bool {
	defaultDNSInstanceHub.mu.RLock()
	client := defaultDNSInstanceHub.clients[instanceID]
	defaultDNSInstanceHub.mu.RUnlock()
	return client != nil
}

// SendDNSMessage enqueues a WebSocket frame to a connected SmartDNS instance.
func SendDNSMessage(instanceID string, message Message) bool {
	defaultDNSInstanceHub.mu.RLock()
	client := defaultDNSInstanceHub.clients[instanceID]
	defaultDNSInstanceHub.mu.RUnlock()
	if client == nil {
		return false
	}
	return client.enqueue(message)
}

// SupportsDNSAliases checks the authenticated worker's declared wire capability.
func SupportsDNSAliases(c *gin.Context) bool { return c.GetHeader("X-DNS-Features") == "cname" }

// DNSInstanceSupportsAliases reports whether the connected instance advertised CNAME support.
func DNSInstanceSupportsAliases(id string) bool {
	defaultDNSInstanceHub.mu.RLock()
	defer defaultDNSInstanceHub.mu.RUnlock()
	client := defaultDNSInstanceHub.clients[id]
	return client != nil && client.supportsAliases
}

func pickConnectedDNSClient(requiresAlias bool) *dnsInstanceClient {
	defaultDNSInstanceHub.mu.RLock()
	defer defaultDNSInstanceHub.mu.RUnlock()
	ids := make([]string, 0, len(defaultDNSInstanceHub.clients))
	for id, client := range defaultDNSInstanceHub.clients {
		if requiresAlias && !client.supportsAliases {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return defaultDNSInstanceHub.clients[ids[0]]
}

// SimulateDNS forwards a simulation request to a connected openflare-dns instance and awaits its response.
func SimulateDNS(ctx context.Context, req protocol.DNSSimulateRequestPayload, requiresAlias bool) (*protocol.DNSSimulateResponsePayload, error) {
	client := pickConnectedDNSClient(requiresAlias)
	if client == nil {
		return nil, ErrNoDNSInstanceConnected
	}
	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}
	respCh := make(chan *protocol.DNSSimulateResponsePayload, 1)
	client.pendingMu.Lock()
	client.pendingSims[req.RequestID] = respCh
	client.pendingMu.Unlock()
	defer func() {
		client.pendingMu.Lock()
		delete(client.pendingSims, req.RequestID)
		client.pendingMu.Unlock()
	}()

	if !client.enqueue(Message{Type: protocol.DNSWSMessageTypeSimulateRequest, Payload: req}) {
		return nil, ErrDNSSimulateDisconnected
	}

	timer := time.NewTimer(dnsSimulateTimeout)
	defer timer.Stop()
	select {
	case resp, ok := <-respCh:
		if !ok || resp == nil {
			return nil, ErrDNSSimulateDisconnected
		}
		return resp, nil
	case <-client.done:
		return nil, ErrDNSSimulateDisconnected
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrDNSSimulateTimeout
	}
}

func wakeAllDNSInstances() {
	defaultDNSInstanceHub.mu.RLock()
	clients := make([]*dnsInstanceClient, 0, len(defaultDNSInstanceHub.clients))
	for _, client := range defaultDNSInstanceHub.clients {
		clients = append(clients, client)
	}
	defaultDNSInstanceHub.mu.RUnlock()

	msg := Message{Type: protocol.DNSWSMessageTypeSnapshotChanged}
	for _, client := range clients {
		client.enqueue(msg)
	}
}

type dnsDisconnectPayload struct {
	Reason string `json:"reason"`
}

func disconnectLocalDNSInstance(instanceID, reason string) bool {
	defaultDNSInstanceHub.mu.Lock()
	client := defaultDNSInstanceHub.clients[instanceID]
	if client != nil {
		delete(defaultDNSInstanceHub.clients, instanceID)
	}
	defaultDNSInstanceHub.mu.Unlock()
	if client == nil {
		return false
	}
	client.failPendingSims()
	client.enqueue(Message{
		Type:    protocol.DNSWSMessageTypeDisconnect,
		Payload: dnsDisconnectPayload{Reason: reason},
	})
	go func() {
		time.Sleep(disconnectFlushGrace)
		client.close()
	}()
	return true
}

func (c *dnsInstanceClient) handleMessage(message Message) {
	if message.Type != protocol.DNSWSMessageTypeSimulateResponse {
		return
	}
	raw, err := json.Marshal(message.Payload)
	if err != nil {
		return
	}
	var payload protocol.DNSSimulateResponsePayload
	if json.Unmarshal(raw, &payload) != nil || payload.RequestID == "" {
		return
	}
	c.pendingMu.Lock()
	ch := c.pendingSims[payload.RequestID]
	delete(c.pendingSims, payload.RequestID)
	c.pendingMu.Unlock()
	if ch != nil {
		select {
		case ch <- &payload:
		default:
		}
	}
}

func (c *dnsInstanceClient) failPendingSims() {
	c.pendingMu.Lock()
	pending := c.pendingSims
	c.pendingSims = make(map[string]chan *protocol.DNSSimulateResponsePayload)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

func (c *dnsInstanceClient) readPump() {
	runReadPumpWithHandler(c.nodeID, c.conn, c.close, "smartdns ws", func(id string) bool {
		return SendDNSMessage(id, Message{Type: messageTypePong})
	}, messageTypePong, c.handleMessage)
}

func (c *dnsInstanceClient) writePump() {
	runWritePump(c.nodeID, c.conn, c.done, c.send, c.close, "smartdns ws")
}
