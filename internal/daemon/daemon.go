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
	Config       *config.Config
	ConfigPath   string
	DB           *storage.Database
	NetworkClient network.NetworkClient
	ModemManager ModemManager
	Timing       *gosync.Timing
	Fragmenter   *protocol.Fragmenter
	Logger       *slog.Logger
	txCh         chan struct{}
	Encoder      encoding.Encoder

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

	var client network.NetworkClient
	var modemMgr ModemManager

	switch cfg.Network.ModemType {
	case "modem73":
		host := cfg.Network.Modem73Host
		if host == "" {
			host = "127.0.0.1"
		}
		port := cfg.Network.Modem73Port
		if port <= 0 {
			port = 8001
		}
		client = network.NewModem73Client(host, port, cfg.Node.Callsign, cfg.Node.SSID, logger)

		// Create and configure Modem73Manager with common + modem-specific config
		modem73Mgr := NewModem73Manager()
		modem73Config := ModemConfig{
			Modem73: &Modem73ModemConfig{
				Common: config.ModemCommonConfig{
					AudioDevice:  cfg.Network.AudioDevice,
					PTTMethod:    cfg.Network.PTTMethod,
					RigctlHost:   cfg.Network.RigctlHost,
					RigctlPort:   cfg.Network.RigctlPort,
					HamlibModel:  cfg.Network.HamlibModel,
					HamlibDevice: cfg.Network.HamlibDevice,
					HamlibBaud:   cfg.Network.HamlibBaud,
					VOXFreq:      cfg.Network.VOXFreq,
					VOXLead:      cfg.Network.VOXLead,
					VOXTail:      cfg.Network.VOXTail,
					ConfigPath:   cfg.Network.Modem73ConfigPath,
					BinaryPath:   cfg.Network.Modem73BinaryPath,
				},
				Host:          cfg.Network.Modem73Host,
				Port:          cfg.Network.Modem73Port,
				ControlPort:   cfg.Network.Modem73ControlPort,
				LANMode:       cfg.Network.Modem73LANMode,
				ModemType:     cfg.Network.Modem73ModemType,
				RobustMode:    cfg.Network.Modem73RobustMode,
				MFSKMode:      cfg.Network.Modem73MFSKMode,
				Modulation:    cfg.Network.Modem73Modulation,
				CodeRate:      cfg.Network.Modem73CodeRate,
				Headless:      cfg.Network.Modem73Headless,
				ExtraArgs:     cfg.Network.Modem73ExtraArgs,
				MFskRx:        cfg.Network.Modem73MFskRx,
				OfdmRx:        cfg.Network.Modem73OfdmRx,
				RobustRx:      cfg.Network.Modem73RobustRx,
				Frag:          cfg.Network.Modem73Frag,
			},
		}
		modem73Mgr.SetConfig(modem73Config)
		modemMgr = modem73Mgr

		// Start the Modem73 process
		if err := modem73Mgr.Start(); err != nil {
			return nil, fmt.Errorf("failed to start Modem73: %w", err)
		}

		// Modem73 uses config file for all settings (like Direwolf).
		// No control port connection needed.

		timing := gosync.NewTiming(cfg.Timing.BaseDelay, cfg.Timing.Jitter)
		fragmenter := protocol.NewFragmenter(cfg.Protocol.FragmentThreshold)
		enc, ok := encoding.DefaultRegistry.GetByName(cfg.Protocol.PayloadEncoding)
		if !ok {
			return nil, fmt.Errorf("unknown payload encoding %q", cfg.Protocol.PayloadEncoding)
		}

		d := &Daemon{
			Config:       cfg,
			DB:           db,
			NetworkClient: client,
			ModemManager: modemMgr,
			Timing:       timing,
			Fragmenter:   fragmenter,
			Logger:       logger,
			txCh:         make(chan struct{}, 1),
			startTime:    time.Now(),
			Encoder:      enc,
		}
		client.SetOnFrame(d.handleReceivedFrame)
		return d, nil

	default: // "direwolf" or empty
		direwolf := network.NewDirewolfClient(
			cfg.Network.DirewolfHost,
			cfg.Network.DirewolfPort,
			cfg.Node.Callsign,
			cfg.Node.SSID,
			time.Duration(cfg.Network.ReconnectInterval)*time.Second,
			logger,
		)

		// Create and configure DirewolfManager with common + modem-specific config
		direwolfMgr := NewDirewolfManager()
		direwolfConfig := ModemConfig{
			Direwolf: &DirewolfModemConfig{
				Common: config.ModemCommonConfig{
					AudioDevice:  cfg.Network.AudioDevice,
					PTTMethod:    cfg.Network.PTTMethod,
					RigctlHost:   cfg.Network.RigctlHost,
					RigctlPort:   cfg.Network.RigctlPort,
					HamlibModel:  cfg.Network.HamlibModel,
					HamlibDevice: cfg.Network.HamlibDevice,
					HamlibBaud:   cfg.Network.HamlibBaud,
					VOXFreq:      cfg.Network.VOXFreq,
					VOXLead:      cfg.Network.VOXLead,
					VOXTail:      cfg.Network.VOXTail,
					ConfigPath:   cfg.Network.DirewolfConfigPath,
				},
			},
		}
		direwolfMgr.SetConfig(direwolfConfig)
		modemMgr = direwolfMgr

		// Start the Direwolf process
		if err := direwolfMgr.Start(); err != nil {
			return nil, fmt.Errorf("failed to start Direwolf: %w", err)
		}

		timing := gosync.NewTiming(cfg.Timing.BaseDelay, cfg.Timing.Jitter)
		fragmenter := protocol.NewFragmenter(cfg.Protocol.FragmentThreshold)
		enc, ok := encoding.DefaultRegistry.GetByName(cfg.Protocol.PayloadEncoding)
		if !ok {
			return nil, fmt.Errorf("unknown payload encoding %q", cfg.Protocol.PayloadEncoding)
		}

		d := &Daemon{
			Config:       cfg,
			DB:           db,
			NetworkClient: direwolf,
			ModemManager: modemMgr,
			Timing:       timing,
			Fragmenter:   fragmenter,
			Logger:       logger,
			txCh:         make(chan struct{}, 1),
			startTime:    time.Now(),
			Encoder:      enc,
		}
		direwolf.SetOnFrame(d.handleReceivedFrame)
		return d, nil
	}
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
	}
	return nil
}

func (d *Daemon) IsConnected() bool {
	return d.NetworkClient.IsConnected()
}

// GetLatestRelease calls the GitHub API to get information about the latest release.
func (d *Daemon) GetLatestRelease() *api.ReleaseInfo {
	req, err := http.NewRequest("GET", "https://api.github.com/repos/dougsko/rfmpd/releases/latest", nil)
	if err != nil {
		d.Logger.Error("Failed to create GitHub API request", "error", err)
		return nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rfmpd-update-checker")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		d.Logger.Error("GitHub API request failed", "error", err)
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		d.Logger.Error("GitHub API returned non-200", "status", resp.StatusCode)
		return nil
	}

	var release struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		d.Logger.Error("Failed to decode GitHub release response", "error", err)
		return nil
	}

	// Find the matching asset for current architecture
	arch := runtime.GOARCH
	// Normalize arm variants
	if arch == "arm" {
		arch = "armv7"
	}

	downloadURL := ""
	for _, asset := range release.Assets {
		if strings.Contains(asset.BrowserDownloadURL, arch) {
			downloadURL = asset.BrowserDownloadURL
			break
		}
	}
	if downloadURL == "" && len(release.Assets) > 0 {
		downloadURL = release.Assets[0].BrowserDownloadURL
	}

	return &api.ReleaseInfo{
		Version:     release.TagName,
		Name:        release.Name,
		Body:        release.Body,
		DownloadURL: downloadURL,
		PublishedAt: release.PublishedAt,
	}
}

// UpdateToLatestRelease downloads and installs the latest release binaries.
func (d *Daemon) UpdateToLatestRelease() error {
	latest := d.GetLatestRelease()
	if latest == nil || latest.DownloadURL == "" {
		return fmt.Errorf("could not get latest release download URL")
	}

	resp, err := http.Get(latest.DownloadURL)
	if err != nil {
		return fmt.Errorf("failed to download release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("failed to download release: HTTP %d", resp.StatusCode)
	}

	// Create temp directory
	tempDir := filepath.Join(os.TempDir(), "rfmpd-update")
	os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}

	// Download tarball
	archive := filepath.Join(tempDir, "release.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		return fmt.Errorf("failed to create archive file: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("failed to copy download: %w", err)
	}
	f.Close()

	// Extract archive
	extractDir := filepath.Join(tempDir, "release")
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return fmt.Errorf("failed to create extract directory: %w", err)
	}
	cmd := exec.Command("tar", "-xzf", archive, "-C", extractDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to extract archive: %w\noutput: %s", err, string(out))
	}

	// Replace binaries
	currentExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	// Determine the binary name based on current architecture
	binName := "rfmpd"
	if runtime.GOARCH == "arm" {
		binName = "rfmpd-armv7"
	} else if runtime.GOARCH == "arm64" {
		binName = "rfmpd-arm64"
	}

	rfmpdSrc := filepath.Join(extractDir, binName)
	rfmpdDisplaySrc := filepath.Join(extractDir, "rfmp-display")

	// Copy rfmpd binary using temp file + rename to avoid "text file busy"
	rfmpdData, err := os.ReadFile(rfmpdSrc)
	if err != nil {
		return fmt.Errorf("failed to read new rfmpd binary: %w", err)
	}
	tmpExe := currentExe + ".tmp"
	if err := os.WriteFile(tmpExe, rfmpdData, 0755); err != nil {
		return fmt.Errorf("failed to write temp rfmpd binary: %w", err)
	}
	if err := os.Rename(tmpExe, currentExe); err != nil {
		return fmt.Errorf("failed to rename rfmpd binary: %w", err)
	}

	// Copy rfmp-display binary using temp file + rename
	rfmpdDisplayData, err := os.ReadFile(rfmpdDisplaySrc)
	if err != nil {
		return fmt.Errorf("failed to read new rfmp-display binary: %w", err)
	}
	displayPath := filepath.Join(filepath.Dir(currentExe), "rfmp-display")
	tmpDisplay := displayPath + ".tmp"
	if err := os.WriteFile(tmpDisplay, rfmpdDisplayData, 0755); err != nil {
		return fmt.Errorf("failed to write temp rfmp-display binary: %w", err)
	}
	if err := os.Rename(tmpDisplay, displayPath); err != nil {
		return fmt.Errorf("failed to rename rfmp-display binary: %w", err)
	}

	// Cleanup temp dir
	os.RemoveAll(tempDir)

	return nil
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

// ModemStatus returns the current status of the modem process.
func (d *Daemon) ModemStatus() map[string]interface{} {
	if d.ModemManager == nil {
		return map[string]interface{}{"running": false}
	}
	status := d.ModemManager.GetStatus()
	return map[string]interface{}{
		"running":       status.Running,
		"pid":           status.PID,
		"uptime_sec":    status.Uptime.Seconds(),
		"restart_count": status.RestartCount,
		"last_exit_code": status.LastExitCode,
		"started_at":    status.StartedAt,
	}
}

// ModemConfig returns the current modem configuration.
func (d *Daemon) ModemConfig() (ModemConfig, error) {
	if d.ModemManager == nil {
		return ModemConfig{}, fmt.Errorf("no modem manager")
	}
	return d.ModemManager.GetConfig(), nil
}

// ModemStart starts the modem process.
func (d *Daemon) ModemStart() error {
	if d.ModemManager == nil {
		return fmt.Errorf("no modem manager")
	}
	return d.ModemManager.Start()
}

// ModemStop stops the running modem process.
func (d *Daemon) ModemStop() error {
	if d.ModemManager == nil {
		return fmt.Errorf("no modem manager")
	}
	return d.ModemManager.Stop()
}

// ModemRestart restarts the modem process.
func (d *Daemon) ModemRestart() error {
	if d.ModemManager == nil {
		return fmt.Errorf("no modem manager")
	}
	return d.ModemManager.Restart()
}

// ModemLogChannel returns the channel for log streaming.
func (d *Daemon) ModemLogChannel() <-chan string {
	if d.ModemManager == nil {
		return nil
	}
	return d.ModemManager.LogChannel()
}

// DirewolfConfig returns the Direwolf config file path and content (for backward compat).
func (d *Daemon) DirewolfConfig() (string, string, error) {
	return ReadConfig()
}

// DirewolfValidateConfigContent validates the given config content string (for backward compat).
func (d *Daemon) DirewolfValidateConfigContent(content string) error {
	return ValidateConfigContent(content)
}

// DirewolfValidateConfig validates the given config file path (for backward compat).
func (d *Daemon) DirewolfValidateConfig(configPath string) error {
	return ValidateConfig(configPath)
}

// DirewolfWriteConfig writes content to the Direwolf config file (for backward compat).
func (d *Daemon) DirewolfWriteConfig(configPath string, content string) error {
	return WriteConfig(configPath, content)
}

// unwrapPayload reverses payload encoding on inbound frames.
//
// Outbound frames are optionally wrapped as [encoding_id][encoded_payload]
// (see internal/encoding). To stay backward-compatible with peers that send
// raw protobuf, we detect those by their leading protobuf wire tag:
//   - 0x0a => field 1 (MSG), length-delimited
//   - 0x12 => field 2 (FRAG), length-delimited
//   - 0x1a => field 3 (SVEC), length-delimited
//
// If the first byte is one of those tags we treat the frame as raw; otherwise
// we assume it carries an encoding header and decode it.
// Modem73Status returns whether the Modem73 control connection is active and the control port.
func (d *Daemon) Modem73Status() (bool, int) {
	if mc, ok := d.NetworkClient.(network.Modem73Controller); ok {
		return mc.IsControlConnected(), mc.ControlPortNumber()
	}
	return false, 0
}

// Modem73ControlRequest sends a control command and returns the raw JSON response.
func (d *Daemon) Modem73ControlRequest(cmd *network.Modem73ControlCommand, timeout time.Duration) ([]byte, error) {
	mc, ok := d.NetworkClient.(network.Modem73Controller)
	if !ok {
		return nil, fmt.Errorf("modem73 client not active")
	}
	if !mc.IsControlConnected() {
		return nil, fmt.Errorf("control port not connected")
	}
	return mc.ControlRequest(cmd, timeout)
}

// SendModem73Command sends a raw command to the Modem73 control port.
func (d *Daemon) SendModem73Command(cmd network.Modem73ControlCommand) error {
	mc, ok := d.NetworkClient.(network.Modem73Controller)
	if !ok {
		return fmt.Errorf("modem73 client not active")
	}
	if !mc.IsControlConnected() {
		return fmt.Errorf("control port not connected")
	}
	return mc.ControlSendCommand(&cmd)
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
