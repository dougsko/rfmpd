package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/dougsko/rfmpd/internal/api"
	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/encoding"
	"github.com/dougsko/rfmpd/internal/network"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
	gosync "github.com/dougsko/rfmpd/internal/sync"
)

type Daemon struct {
	Config        *config.Config
	ConfigPath    string
	DB            *storage.Database
	NetworkClient network.NetworkClient
	Timing        *gosync.Timing
	Fragmenter    *protocol.Fragmenter
	Logger        *slog.Logger
	txCh          chan struct{}
	Encoder       encoding.Encoder

	startTime    time.Time
	apiServer    APIBroadcaster
	lastReceived time.Time // last time a MSG/FRAG frame was received; used for backoff
}

type APIBroadcaster interface {
	BroadcastMessage(data map[string]interface{})
}

func New(cfg *config.Config, logger *slog.Logger) (*Daemon, error) {
	db, err := storage.Open(cfg.Storage.DatabasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Create KISS client based on configured host/port
	// Works with any KISS-compatible modem (Direwolf, Modem73, KissTNC, etc.)
	host := cfg.Network.KISSHost
	if host == "" {
		host = "127.0.0.1"
	}
	port := cfg.Network.KISSPort
	if port <= 0 {
		port = 8001
	}
	reconnectInterval := time.Duration(cfg.Network.ReconnectInterval) * time.Second
	if reconnectInterval <= 0 {
		reconnectInterval = 5 * time.Second
	}

	var client network.NetworkClient
	// Use Modem73Client as the generic KISS client (it's just a KISS TCP client)
	client = network.NewModem73Client(host, port, cfg.Node.Callsign, cfg.Node.SSID, logger)

	timing := gosync.NewTiming(cfg.Timing.BaseDelay, cfg.Timing.Jitter)
	fragmenter := protocol.NewFragmenter(cfg.Protocol.FragmentThreshold)
	enc, ok := encoding.DefaultRegistry.GetByName(cfg.Protocol.PayloadEncoding)
	if !ok {
		return nil, fmt.Errorf("unknown payload encoding %q", cfg.Protocol.PayloadEncoding)
	}

	d := &Daemon{
		Config:        cfg,
		DB:            db,
		NetworkClient: client,
		Timing:        timing,
		Fragmenter:    fragmenter,
		Logger:        logger,
		txCh:          make(chan struct{}, 1),
		startTime:     time.Now(),
		Encoder:       enc,
	}
	client.SetOnFrame(d.handleReceivedFrame)
	return d, nil
}

func (d *Daemon) SetAPIServer(s APIBroadcaster) {
	d.apiServer = s
}

func (d *Daemon) NotifyTransmission(frameType, frameData string, delaySeconds float64) error {
	if err := d.DB.QueueTransmission(frameType, frameData, delaySeconds); err != nil {
		return err
	}
	return nil
}

func (d *Daemon) Run(ctx context.Context) error {
	if !d.Config.Network.OfflineMode {
		go d.NetworkClient.Run(ctx)
	}

	go d.transmissionLoop(ctx)
	go d.syncLoop(ctx)
	go d.cleanupLoop(ctx)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.DB.TxNotify():
				select {
				case d.txCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	// ----- announce presence -----
	d.Logger.Info("RFMP daemon started, broadcasting SVEC")
	go d.broadcastSVEC()
	<-ctx.Done()
	d.DB.Close()
	return nil
}

func (d *Daemon) handleReceivedFrame(info []byte) {
	// Unwrap payload encoding if present (auto-detect raw vs encoded frames)
	payload := d.unwrapPayload(info)
	if payload == nil {
		d.Logger.Debug("Failed to unwrap payload")
		return
	}

	frame, err := protocol.Decode(payload)
	if err != nil {
		d.Logger.Debug("Failed to decode frame", "error", err)
		return
	}

	switch f := frame.(type) {
	case *protocol.MSG:
		d.handleMSG(f)
	case *protocol.FRAG:
		d.handleFRAG(f)
	case *protocol.SVEC:
		d.handleSVEC(f)
	}
}

func (d *Daemon) handleMSG(msg *protocol.MSG) {
	msgIDHex := protocol.IDToHex(msg.ID)

	isNew, err := d.DB.MarkSeenIfNew(msgIDHex, nil)
	if err != nil || !isNew {
		return
	}

	d.lastReceived = time.Now()

	var replyToStr *string
	if msg.ReplyTo != nil {
		s := protocol.IDToHex(*msg.ReplyTo)
		replyToStr = &s
	}

	var authorVal interface{}
	if msg.Author != "" {
		authorVal = msg.Author
	}
	msgData := map[string]interface{}{
		"id":        msgIDHex,
		"from_node": msg.FromNode,
		"author":    authorVal,
		"timestamp": protocol.FormatTimestamp(msg.Time),
		"channel":   msg.Channel,
		"reply_to":  replyToStr,
		"body":      msg.Body,
		"seq":       msg.Seq,
		"raw_frame": "",
	}

	if _, err := d.DB.SaveMessage(msgData); err != nil {
		d.Logger.Error("Failed to save message", "id", msgIDHex, "error", err)
	}

	if d.apiServer != nil {
		clientMsg := d.serializeForClient(msgData)
		d.apiServer.BroadcastMessage(clientMsg)
	}

	if msg.FromNode == d.fullCallsign() {
		return
	}

	delay := d.Timing.CalculateRebroadcastDelay()
	frags := d.Fragmenter.FragmentMessage(msg)
	if len(frags) > 0 {
		for i, frag := range frags {
			fragData, err := json.Marshal(frag.ToDict())
			if err != nil {
				d.Logger.Error("Failed to marshal fragment", "error", err)
				continue
			}
			fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
			if err := d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds()); err != nil {
				d.Logger.Error("Failed to queue fragment", "error", err)
			}
		}
	} else {
		frameData, err := json.Marshal(msg.ToDict())
		if err != nil {
			d.Logger.Error("Failed to marshal message", "error", err)
			return
		}
		if err := d.NotifyTransmission("MSG", string(frameData), delay.Seconds()); err != nil {
			d.Logger.Error("Failed to queue message", "error", err)
		}
	}
	if err := d.DB.MarkSeen(msgIDHex, nil, true); err != nil {
		d.Logger.Error("Failed to mark seen", "id", msgIDHex, "error", err)
	}
	d.DB.IncrementRebroadcastCount(msgIDHex)
}

func (d *Daemon) handleFRAG(frag *protocol.FRAG) {
	msgIDHex := protocol.IDToHex(frag.MessageID)
	idx := frag.Idx
	isNew, err := d.DB.MarkSeenIfNew(msgIDHex, &idx)
	if err != nil || !isNew {
		return
	}

	d.lastReceived = time.Now()

	d.DB.SaveFragment(msgIDHex, frag.Idx, frag.Total, frag.Data)

	_, reassembled := d.Fragmenter.AddFragment(frag)
	if reassembled != nil {
		d.handleMSG(reassembled)
	}
}

func (d *Daemon) handleSVEC(svec *protocol.SVEC) {
	d.DB.MarkSeen(svec.FromNode, nil, false)
	d.DB.UpdateNodeSync(svec.FromNode)

	ourClock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	// Build a merged set of all nodes to check
	nodesToCheck := make(map[string]int)
	for node, remoteSeq := range svec.Vector {
		nodesToCheck[node] = remoteSeq
	}
	// Add nodes we know about but the remote doesn't (implicit seq 0)
	for node := range ourClock {
		if _, ok := nodesToCheck[node]; !ok {
			nodesToCheck[node] = 0
		}
	}

	for node, remoteSeq := range nodesToCheck {
		if node == svec.FromNode {
			continue
		}

		msgs, err := d.DB.GetMessagesAfterSeq(node, remoteSeq)
		if err != nil || len(msgs) == 0 {
			continue
		}
		for _, msg := range msgs {
			msgFrame := d.messageRowToFrame(msg)
			if msgFrame == nil {
				continue
			}

			delay := d.Timing.CalculateRebroadcastDelay()
			frags := d.Fragmenter.FragmentMessage(msgFrame)
			if len(frags) > 0 {
				for i, frag := range frags {
					fragData, err := json.Marshal(frag.ToDict())
					if err != nil {
						d.Logger.Error("failed to marshal fragment", "err", err)
						continue
					}
					fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
					d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds())
				}
			} else {
				frameData, err := json.Marshal(msgFrame.ToDict())
				if err != nil {
					d.Logger.Error("failed to marshal message frame", "err", err)
					continue
				}
				d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
			}
		}
	}
}

func (d *Daemon) transmissionLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.txCh:
		case <-time.After(1 * time.Second):
		}

		item, err := d.DB.GetNextTransmission()
		if err != nil {
			continue
		}

		if item == nil {
			continue
		}

		id := item["id"].(int64)
		frameType := item["frame_type"].(string)
		frameData := item["frame_data"].(string)

		var frameDict map[string]string
		if err := json.Unmarshal([]byte(frameData), &frameDict); err != nil {
			d.DB.MarkTransmitted(id)
			continue
		}

		var frame protocol.Frame
		switch frameType {
		case "MSG":
			frame, _ = protocol.MSGFromDict(frameDict)
		case "FRAG":
			frame, _ = protocol.FRAGFromDict(frameDict)
		case "SVEC":
			frame, _ = protocol.SVECFromDict(frameDict)
		default:
			d.DB.MarkTransmitted(id)
			continue
		}

		if frame == nil {
			d.DB.MarkTransmitted(id)
			continue
		}

		encoded, err := protocol.Encode(frame)
		if err != nil {
			d.Logger.Error("Failed to encode frame", "type", frameType, "error", err)
			d.DB.MarkTransmitted(id)
			continue
		}
		// Apply payload encoding if configured
		if d.Encoder != nil && d.Encoder.EncodingID() != 0x00 {
			wrapped, err := encoding.EncodeWithHeader(encoding.DefaultRegistry, d.Encoder.Name(), encoded)
			if err != nil {
				d.Logger.Error("Failed to apply payload encoding", "error", err)
				d.DB.MarkTransmitted(id)
				continue
			}
			encoded = wrapped
		}
		if err := d.NetworkClient.SendFrame(encoded); err != nil {
			d.DB.MarkTransmissionFailed(id, 3)
			time.Sleep(1 * time.Second)
			continue
		}

		d.DB.MarkTransmitted(id)
		d.Timing.RecordTransmission()

		// Mark the message as transmitted if this was a MSG frame
		if frameType == "MSG" {
			if msgID, ok := frameDict["id"]; ok {
				d.DB.MarkMessageTransmitted(msgID)
			}
		}
	}
}

// syncLoop periodically broadcasts SVEC (the vector-clock heartbeat). It
// implements a received-activity-only exponential backoff: when no messages
// have been heard since the previous tick, the interval doubles (capped at
// 10 minutes). As soon as any inbound message arrives, the interval resets
// to the configured base cadence. Outbound chatter alone does NOT prevent
// backoff, so a node transmitting into silence will still slow its heartbeat.
func (d *Daemon) syncLoop(ctx context.Context) {
	baseInterval := time.Duration(d.Config.Sync.SyncInterval) * time.Second
	minInterval := time.Duration(d.Config.Sync.MinInterval) * time.Second
	if minInterval <= 0 {
		minInterval = time.Second
	}
	maxInterval := time.Duration(d.Config.Sync.MaxInterval) * time.Second
	if maxInterval <= 0 {
		maxInterval = 10 * time.Minute
	}
	if baseInterval <= 0 {
		baseInterval = time.Minute
	}
	interval := baseInterval
	lastSync := time.Now()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Activity since the last heartbeat resets us to base cadence.
			// A zero lastReceived means we have never heard anything, in
			// which case we start at base and only back off on later ticks.
			activity := d.lastReceived.After(lastSync)

			d.broadcastSVEC()
			lastSync = time.Now()

			if activity {
				if interval != baseInterval {
					d.Logger.Info("activity heard; restoring base sync interval",
						"interval_sec", baseInterval.Seconds())
				}
				interval = baseInterval
			} else {
				next := interval * 2
				if next > maxInterval {
					next = maxInterval
				}
				if next < minInterval {
					next = minInterval
				}
				if next != interval {
					d.Logger.Info("no recent activity; backing off sync interval",
						"interval_sec", next.Seconds())
				}
				interval = next
			}
			ticker.Reset(interval)
		}
	}
}

func (d *Daemon) broadcastSVEC() {
	clock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	svec := &protocol.SVEC{
		FromNode: d.fullCallsign(),
		Vector:   clock,
	}

	frameData, err2 := json.Marshal(svec.ToDict())
	if err2 != nil {
		d.Logger.Error("failed to marshal SVEC", "err", err2)
		return
	}
	delay := d.Timing.CalculateSyncDelay()
	d.NotifyTransmission("SVEC", string(frameData), delay.Seconds())
}

func (d *Daemon) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.DB.CleanupSeenCache(3600)
			d.DB.CleanupTransmissionQueue()
			d.DB.CleanupOldFragments(3600)
			d.Fragmenter.CleanupExpired()
		}
	}
}

func (d *Daemon) fullCallsign() string {
	return d.Config.FullCallsign()
}

// API interface methods

func (d *Daemon) SendMessage(channel, body string, replyTo *string, author *string) (map[string]interface{}, error) {
	fromNode := d.fullCallsign()

	senderForID := fromNode
	if author != nil && *author != "" {
		senderForID = *author
	}

	now := time.Now()
	epoch := protocol.ToEpoch(now)
	msgID := protocol.GenerateMessageID(senderForID, epoch, body)
	msgIDHex := protocol.IDToHex(msgID)
	ts := protocol.FormatTimestamp(now)

	msgData := map[string]interface{}{
		"id":        msgIDHex,
		"from_node": fromNode,
		"author":    author,
		"timestamp": ts,
		"channel":   channel,
		"reply_to":  replyTo,
		"body":      body,
		"raw_frame": "",
	}

	_, seq, err := d.DB.SaveMessageWithSeq(msgData, fromNode)
	if err != nil {
		return nil, err
	}

	var authorStr string
	if author != nil {
		authorStr = *author
	}
	msg := &protocol.MSG{
		ID:       msgID,
		FromNode: fromNode,
		Time:     now.UTC(),
		Channel:  channel,
		Body:     body,
		Seq:      &seq,
		Author:   authorStr,
	}
	if replyTo != nil {
		replyID, err := protocol.IDFromHex(*replyTo)
		if err == nil {
			msg.ReplyTo = &replyID
		}
	}

	frags := d.Fragmenter.FragmentMessage(msg)
	if len(frags) > 0 {
		for i, frag := range frags {
			frameData, _ := json.Marshal(frag.ToDict())
			delay := d.Timing.CalculateFragmentDelay(i, len(frags))
			d.NotifyTransmission("FRAG", string(frameData), delay.Seconds())
		}
	} else {
		frameData, _ := json.Marshal(msg.ToDict())
		delay := d.Timing.CalculateDelay()
		d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
	}

	d.DB.MarkSeen(msgIDHex, nil, false)

	if author != nil && *author != "" {
		d.DB.UpdateUserStats(*author)
	}

	result := d.serializeForClient(msgData)

	if d.apiServer != nil {
		d.apiServer.BroadcastMessage(result)
	}

	return result, nil
}

func (d *Daemon) GetStats() (map[string]interface{}, error) {
	uptime := time.Since(d.startTime).Seconds()
	msgCount, _ := d.DB.GetMessageCount()
	activeNodes, _ := d.DB.GetActiveNodes(3600)
	vectorClock, _ := d.DB.GetVectorClock()

	return map[string]interface{}{
		"uptime_seconds": uptime,
		"message_count":  msgCount,
		"active_nodes":   len(activeNodes),
		"vector_clock":   vectorClock,
		"timing":         d.Timing.GetStats(),
	}, nil
}

func (d *Daemon) GetConfig() (string, int, string) {
	return d.Config.Node.Callsign, d.Config.Node.SSID, d.fullCallsign()
}

func (d *Daemon) SetCallsign(callsign string, ssid int) error {
	d.Config.Node.Callsign = strings.ToUpper(callsign)
	d.Config.Node.SSID = ssid
	if dc, ok := d.NetworkClient.(*network.DirewolfClient); ok {
		dc.Callsign = d.Config.Node.Callsign
		dc.SSID = d.Config.Node.SSID
	} else if mc, ok := d.NetworkClient.(*network.Modem73Client); ok {
		mc.Callsign = d.Config.Node.Callsign
		mc.SSID = d.Config.Node.SSID
	}

	savePath := d.ConfigPath
	if savePath == "" {
		savePath = d.Config.LoadedFrom
	}
	if savePath != "" {
		if err := d.Config.SaveToFile(savePath); err != nil {
			d.Logger.Warn("Failed to persist config change", "error", err)
		}
	}
	return nil
}

func (d *Daemon) GetFullConfig() *config.Config {
	return d.Config
}

// SetPayloadEncoding updates the active payload encoder at runtime.
// It validates the encoding name, updates the daemon's Encoder field, and
// persists the change to the config file if a path is known.
func (d *Daemon) SetPayloadEncoding(name string) error {
	enc, ok := encoding.DefaultRegistry.GetByName(name)
	if !ok {
		return fmt.Errorf("unknown payload encoding %q", name)
	}
	d.Encoder = enc
	d.Config.Protocol.PayloadEncoding = name

	savePath := d.ConfigPath
	if savePath == "" {
		savePath = d.Config.LoadedFrom
	}
	if savePath != "" {
		if err := d.Config.SaveToFile(savePath); err != nil {
			d.Logger.Warn("Failed to persist payload encoding change", "error", err)
		}
	}
	return nil
}

func (d *Daemon) SaveConfig(cfg *config.Config) error {
	path := d.ConfigPath
	if path == "" {
		path = d.Config.LoadedFrom
	}
	if path == "" {
		return fmt.Errorf("no config file path known")
	}
	cfg.LoadedFrom = path
	if err := cfg.SaveToFile(path); err != nil {
		return err
	}
	// Apply the change to the in-memory config so GET /config and live
	// behavior reflect it immediately, even when no systemd restart happens
	// (e.g. running the binary directly instead of as a service).
	*d.Config = *cfg
	if dc, ok := d.NetworkClient.(*network.DirewolfClient); ok {
		dc.Callsign = d.Config.Node.Callsign
		dc.SSID = d.Config.Node.SSID
	} else if mc, ok := d.NetworkClient.(*network.Modem73Client); ok {
		mc.Callsign = d.Config.Node.Callsign
		mc.SSID = d.Config.Node.SSID
	}
	return nil
}

func (d *Daemon) IsConnected() bool {
	return d.NetworkClient.IsConnected()
}

// ReleaseAsset represents a GitHub release asset.
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// GitHubRelease represents a GitHub release response.
type GitHubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	PublishedAt string        `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
}

// platformName returns the platform name used in release assets for the current architecture.
func platformName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "amd64"
	case "arm64":
		return "arm64"
	case "arm":
		return "armv7"
	default:
		return runtime.GOARCH
	}
}

// binaryName returns the binary name inside the release archive for the current architecture.
func binaryName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "rfmpd-amd64"
	case "arm64":
		return "rfmpd-arm64"
	case "arm":
		return "rfmpd-armv7"
	default:
		return "rfmpd"
	}
}

// displayBinaryName returns the display binary name inside the release archive.
func displayBinaryName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "rfmp-display-amd64"
	case "arm64":
		return "rfmp-display-arm64"
	case "arm":
		return "rfmp-display-armv7"
	default:
		return "rfmp-display"
	}
}

// getGitHubToken returns a GitHub token from environment if available.
func getGitHubToken() string {
	return os.Getenv("GITHUB_TOKEN")
}

// doGitHubRequest makes an authenticated request to GitHub API with retries.
func (d *Daemon) doGitHubRequest(url string) (*http.Response, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "rfmpd-update-checker")
		
		if token := getGitHubToken(); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			d.Logger.Warn("GitHub API request failed, retrying", "attempt", attempt, "error", err)
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}

		if resp.StatusCode == 403 {
			// Rate limited - check headers
			resetTime := resp.Header.Get("X-RateLimit-Reset")
			resp.Body.Close()
			if resetTime != "" {
				d.Logger.Warn("GitHub API rate limited", "reset", resetTime)
			}
			lastErr = fmt.Errorf("rate limited (status 403)")
			time.Sleep(5 * time.Second)
			continue
		}

		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("GitHub API returned %d: %s", resp.StatusCode, string(body))
			if resp.StatusCode >= 500 {
				// Retry on server errors
				time.Sleep(time.Duration(attempt) * 2 * time.Second)
				continue
			}
			return nil, lastErr
		}

		return resp, nil
	}

	return nil, fmt.Errorf("after 3 attempts: %w", lastErr)
}

// GetLatestRelease calls the GitHub API to get information about the latest release.
func (d *Daemon) GetLatestRelease() *api.ReleaseInfo {
	const repoURL = "https://api.github.com/repos/dougsko/rfmpd/releases/latest"

	resp, err := d.doGitHubRequest(repoURL)
	if err != nil {
		d.Logger.Error("Failed to get latest release", "error", err)
		return nil
	}
	defer resp.Body.Close()

	var release GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		d.Logger.Error("Failed to decode GitHub release response", "error", err)
		return nil
	}

	if len(release.Assets) == 0 {
		d.Logger.Error("No assets found in release", "tag", release.TagName)
		return nil
	}

	// Find the matching asset for current platform
	targetPlatform := platformName()
	expectedAssetName := fmt.Sprintf("rfmpd-%s-linux-%s.tar.gz", strings.TrimPrefix(release.TagName, "v"), targetPlatform)
	
	var downloadURL string
	for _, asset := range release.Assets {
		if asset.Name == expectedAssetName {
			downloadURL = asset.BrowserDownloadURL
			d.Logger.Debug("Found matching release asset", "asset", asset.Name, "platform", targetPlatform)
			break
		}
	}

	// Fallback: try to match by platform in URL
	if downloadURL == "" {
		for _, asset := range release.Assets {
			if strings.Contains(asset.Name, targetPlatform) && strings.HasSuffix(asset.Name, ".tar.gz") {
				downloadURL = asset.BrowserDownloadURL
				d.Logger.Debug("Found fallback release asset", "asset", asset.Name)
				break
			}
		}
	}

	if downloadURL == "" {
		d.Logger.Error("No matching release asset found for platform", "platform", targetPlatform, "available_assets", release.Assets)
		return nil
	}

	return &api.ReleaseInfo{
		Version:     release.TagName,
		Name:        release.Name,
		Body:        release.Body,
		DownloadURL: downloadURL,
		PublishedAt: release.PublishedAt,
	}
}

// UpdateResult contains the result of an update operation.
type UpdateResult struct {
	Success      bool
	Version      string
	Error        string
	RestartNeeded bool
}

// UpdateToLatestRelease downloads and installs the latest release binaries.
func (d *Daemon) UpdateToLatestRelease() error {
	result := d.performUpdate()
	if result.Error != "" {
		return fmt.Errorf("%s", result.Error)
	}
	return nil
}

// performUpdate does the actual update work and returns detailed result.
func (d *Daemon) performUpdate() UpdateResult {
	latest := d.GetLatestRelease()
	if latest == nil || latest.DownloadURL == "" {
		return UpdateResult{Error: "could not get latest release download URL"}
	}

	d.Logger.Info("Downloading release", "version", latest.Version, "url", latest.DownloadURL)

	// Download with retries
	var resp *http.Response
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err = http.Get(latest.DownloadURL)
		if err != nil {
			d.Logger.Warn("Download failed, retrying", "attempt", attempt, "error", err)
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			d.Logger.Warn("Download returned non-200, retrying", "attempt", attempt, "status", resp.StatusCode)
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}
		break
	}
	if err != nil || resp == nil {
		return UpdateResult{Error: fmt.Sprintf("failed to download release after retries: %v", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return UpdateResult{Error: fmt.Sprintf("failed to download release: HTTP %d", resp.StatusCode)}
	}

	// Create temp directory
	tempDir := filepath.Join(os.TempDir(), "rfmpd-update")
	os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to create temp directory: %v", err)}
	}
	defer os.RemoveAll(tempDir)

	// Download tarball with progress
	archive := filepath.Join(tempDir, "release.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to create archive file: %v", err)}
	}

	// Copy with progress logging
	written, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to copy download: %v", err)}
	}
	d.Logger.Info("Downloaded release archive", "bytes", written)

	// Verify download size matches expected
	if resp.ContentLength > 0 && written != resp.ContentLength {
		d.Logger.Warn("Download size mismatch", "expected", resp.ContentLength, "got", written)
	}

	// Extract archive
	extractDir := filepath.Join(tempDir, "release")
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to create extract directory: %v", err)}
	}

	cmd := exec.Command("tar", "-xzf", archive, "-C", extractDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to extract archive: %v\noutput: %s", err, string(out))}
	}

	// Verify extracted binaries exist
	rfmpdSrc := filepath.Join(extractDir, binaryName())
	rfmpdDisplaySrc := filepath.Join(extractDir, displayBinaryName())

	if _, err := os.Stat(rfmpdSrc); err != nil {
		// List what we actually got for debugging
		entries, _ := os.ReadDir(extractDir)
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		return UpdateResult{Error: fmt.Sprintf("rfmpd binary not found in archive (expected %s, found %v)", binaryName(), names)}
	}

	if _, err := os.Stat(rfmpdDisplaySrc); err != nil {
		d.Logger.Warn("rfmp-display binary not found in archive, skipping", "expected", displayBinaryName())
	}

	// Get current executable path
	currentExe, err := os.Executable()
	if err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to get executable path: %v", err)}
	}

	// Resolve symlinks to get actual binary path
	currentExe, err = filepath.EvalSymlinks(currentExe)
	if err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to resolve executable path: %v", err)}
	}

	// Backup current binary before replacing
	backupExe := currentExe + ".bak"
	if err := os.Rename(currentExe, backupExe); err != nil {
		return UpdateResult{Error: fmt.Sprintf("failed to backup current binary: %v", err)}
	}

	// Replace rfmpd binary
	rfmpdData, err := os.ReadFile(rfmpdSrc)
	if err != nil {
		// Restore backup on failure
		os.Rename(backupExe, currentExe)
		return UpdateResult{Error: fmt.Sprintf("failed to read new rfmpd binary: %v", err)}
	}

	if err := os.WriteFile(currentExe, rfmpdData, 0755); err != nil {
		os.Rename(backupExe, currentExe)
		return UpdateResult{Error: fmt.Sprintf("failed to write new rfmpd binary: %v", err)}
	}

	// Verify new binary is executable
	if err := os.Chmod(currentExe, 0755); err != nil {
		os.Rename(backupExe, currentExe)
		return UpdateResult{Error: fmt.Sprintf("failed to set permissions on new binary: %v", err)}
	}

	// Replace rfmp-display binary if it exists
	displayPath := filepath.Join(filepath.Dir(currentExe), "rfmp-display")
	if _, err := os.Stat(rfmpdDisplaySrc); err == nil {
		rfmpdDisplayData, err := os.ReadFile(rfmpdDisplaySrc)
		if err != nil {
			d.Logger.Warn("Failed to read new rfmp-display binary", "error", err)
		} else {
			// Backup display binary
			displayBackup := displayPath + ".bak"
			os.Rename(displayPath, displayBackup)
			
			if err := os.WriteFile(displayPath, rfmpdDisplayData, 0755); err != nil {
				d.Logger.Warn("Failed to write new rfmp-display binary", "error", err)
				os.Rename(displayBackup, displayPath)
			} else {
				os.Chmod(displayPath, 0755)
			}
		}
	}

	// Clean up backups on success
	os.Remove(backupExe)
	os.Remove(displayPath + ".bak")

	d.Logger.Info("Update completed successfully", "version", latest.Version)
	return UpdateResult{Success: true, Version: latest.Version, RestartNeeded: true}
}

// RestartService attempts to restart the rfmpd service.
func (d *Daemon) RestartService() error {
	d.Logger.Info("Attempting to restart rfmpd service")

	// Try systemctl restart (works for both system and user services with --user)
	commands := [][]string{
		{"systemctl", "restart", "rfmpd"},
		{"systemctl", "--user", "restart", "rfmpd"},
	}

	var lastErr error
	for _, cmd := range commands {
		d.Logger.Debug("Trying restart command", "cmd", cmd)
		if err := exec.Command(cmd[0], cmd[1:]...).Run(); err == nil {
			d.Logger.Info("Service restarted successfully", "cmd", cmd)
			return nil
		} else {
			lastErr = err
			d.Logger.Debug("Restart command failed", "cmd", cmd, "error", err)
		}
	}
	d.Logger.Info("All systemctl restart attempts failed", "last_error", lastErr)

	// Fallback: self-restart by re-executing
	d.Logger.Info("systemctl restart failed, attempting self-restart")
	currentExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path for restart: %w", err)
	}

	// Use syscall.Exec to replace current process
	return syscall.Exec(currentExe, os.Args, os.Environ())
}

func (d *Daemon) GetDB() interface{} {
	return d.DB
}

func (d *Daemon) messageRowToFrame(msg *storage.MessageRow) *protocol.MSG {
	id, err := protocol.IDFromHex(msg.ID)
	if err != nil {
		return nil
	}
	ts, err := protocol.ParseTimestamp(msg.Timestamp)
	if err != nil {
		return nil
	}
	var authorStr string
	if msg.Author != nil {
		authorStr = *msg.Author
	}
	frame := &protocol.MSG{
		ID:       id,
		FromNode: msg.FromNode,
		Time:     ts,
		Channel:  msg.Channel,
		Body:     msg.Body,
		Seq:      msg.Seq,
		Author:   authorStr,
	}
	if msg.ReplyTo != nil {
		replyID, err := protocol.IDFromHex(*msg.ReplyTo)
		if err == nil {
			frame.ReplyTo = &replyID
		}
	}
	return frame
}

func (d *Daemon) serializeForClient(msg map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{
		"id":        msg["id"],
		"from_node": msg["from_node"],
		"author":    msg["author"],
		"timestamp": msg["timestamp"],
		"channel":   msg["channel"],
		"reply_to":  msg["reply_to"],
		"body":      msg["body"],
	}

	if ra, ok := msg["received_at"]; ok {
		switch v := ra.(type) {
		case int64:
			result["received_at"] = time.Unix(v, 0).Format(time.RFC3339)
		default:
			result["received_at"] = time.Now().Format(time.RFC3339)
		}
	} else {
		result["received_at"] = time.Now().Format(time.RFC3339)
	}
	result["transmitted_at"] = nil
	return result
}

func (d *Daemon) unwrapPayload(info []byte) []byte {
	if len(info) == 0 {
		return nil
	}
	switch info[0] {
	case 0x0a, 0x12, 0x1a:
		// Raw protobuf frame — no encoding header.
		return info
	}
	decoded, err := encoding.DecodeWithHeader(encoding.DefaultRegistry, info)
	if err != nil {
		d.Logger.Debug("Failed to decode payload encoding", "error", err)
		return nil
	}
	return decoded
}