/**
 * RFMP Web UI - Main Application
 * A Twitter-like interface for RF Microblogging
 */

// Global app state
// Derive API and WS URLs from the page location so remote clients
// connect to the server that served the UI instead of localhost.
const inferredApiUrl = (window.RFMP_CONFIG && window.RFMP_CONFIG.apiUrl)
    || `${window.location.protocol}//${window.location.host}`;
const inferredWsUrl = (window.RFMP_CONFIG && window.RFMP_CONFIG.wsUrl)
    || `${window.location.protocol === 'https:' ? 'wss:' : 'ws:'}//${window.location.host}/stream`;

// Maximum messages to keep in memory to prevent memory leaks
const MAX_MESSAGES = 500;

// HTML Templates
const SETTINGS_FORM_TEMPLATE = (cfg, nickname, theme) => {
    const node = cfg.node || {};
    const network = cfg.network || {};
    const sync = cfg.sync || {};
    const logging = cfg.logging || {};
    const protocol = cfg.protocol || {};
    const timing = cfg.timing || {};
    const storage = cfg.storage || {};

    return `
        <div class="settings-form">
            <div class="settings-group">
                <h3>Session</h3>
                <label>Nickname<input type="text" id="cfg-nickname" value="${escapeHtml(nickname)}" placeholder="Session nickname"></label>
                <label>Callsign<input type="text" id="cfg-callsign" value="${escapeHtml(node.callsign || '')}"></label>
                <label>SSID<input type="number" id="cfg-ssid" value="${node.ssid || 0}" min="0" max="15"></label>
            </div>
            <div class="settings-group">
                <h3>Network</h3>
                <label>KISS TNC Host<input type="text" id="cfg-dw-host" value="${escapeHtml(network.kiss_host || '')}"></label>
                <label>KISS TNC Port<input type="number" id="cfg-dw-port" value="${network.kiss_port || 8001}"></label>
            </div>
            <div class="settings-group">
                <h3>Sync</h3>
                <label>Sync Interval (sec)<input type="number" id="cfg-sync-interval" value="${sync.sync_interval || 60}" min="5"></label>
                <label>Sync Interval Max (sec)<input type="number" id="cfg-sync-interval-max" value="${sync.sync_interval_max || 600}" min="5"></label>
            </div>
            <div class="settings-group">
                <h3>Storage</h3>
                <label>Database Path<input type="text" id="cfg-db-path" value="${escapeHtml(storage.database_path || './rfmpd/messages.db')}"></label>
            </div>
            <div class="settings-group">
                <h3>Protocol</h3>
                <label>Fragment Threshold (bytes)<input type="number" id="cfg-fragment-threshold" value="${protocol.fragment_threshold || 200}" min="1"></label>
            </div>
            <div class="settings-group">
                <h3>Timing</h3>
                <label>Base Delay (sec)<input type="number" step="0.1" id="cfg-base-delay" value="${timing.base_delay || 0.2}" min="0"></label>
                <label>Jitter (sec)<input type="number" step="0.1" id="cfg-jitter" value="${timing.jitter || 0.4}" min="0"></label>
            </div>
            <div class="settings-group">
                <h3>Logging</h3>
                <label>Level
                    <select id="cfg-log-level">
                        <option value="debug" ${logging.level === 'debug' ? 'selected' : ''}>debug</option>
                        <option value="info" ${logging.level === 'info' ? 'selected' : ''}>info</option>
                        <option value="warn" ${logging.level === 'warn' ? 'selected' : ''}>warn</option>
                        <option value="error" ${logging.level === 'error' ? 'selected' : ''}>error</option>
                    </select>
                </label>
                <label>Log File<input type="text" id="cfg-log-file" value="${escapeHtml(logging.file || '')}"></label>
                <label>Max Size (MB)<input type="number" id="cfg-log-max-size" value="${(logging.max_size / 1048576) || 10}" min="1"></label>
                <label>Backup Count<input type="number" id="cfg-log-backup-count" value="${logging.backup_count || 5}" min="0"></label>
            </div>
            <div class="settings-group">
                <h3>Payload Encoding</h3>
                <label>Encoding
                    <select id="cfg-encoding">
                        <option value="none" ${cfg.protocol && cfg.protocol.payload_encoding === 'none' || !cfg.protocol && 'none' ? 'selected' : ''}>none</option>
                        <option value="gzip" ${cfg.protocol && cfg.protocol.payload_encoding === 'gzip' ? 'selected' : ''}>gzip</option>
                        <option value="deflate" ${cfg.protocol && cfg.protocol.payload_encoding === 'deflate' ? 'selected' : ''}>deflate</option>
                        <option value="xor" ${cfg.protocol && cfg.protocol.payload_encoding === 'xor' ? 'selected' : ''}>xor</option>
                        <option value="reverse" ${cfg.protocol && cfg.protocol.payload_encoding === 'reverse' ? 'selected' : ''}>reverse</option>
                        <option value="shift" ${cfg.protocol && cfg.protocol.payload_encoding === 'shift' ? 'selected' : ''}>shift</option>
                        <option value="nibbleswap" ${cfg.protocol && cfg.protocol.payload_encoding === 'nibbleswap' ? 'selected' : ''}>nibbleswap</option>
                        <option value="bitrotate" ${cfg.protocol && cfg.protocol.payload_encoding === 'bitrotate' ? 'selected' : ''}>bitrotate</option>
                        <option value="lzw" ${cfg.protocol && cfg.protocol.payload_encoding === 'lzw' ? 'selected' : ''}>lzw</option>
                        <option value="base32" ${cfg.protocol && cfg.protocol.payload_encoding === 'base32' ? 'selected' : ''}>base32</option>
                        <option value="hex" ${cfg.protocol && cfg.protocol.payload_encoding === 'hex' ? 'selected' : ''}>hex</option>
                        <option value="zlib" ${cfg.protocol && cfg.protocol.payload_encoding === 'zlib' ? 'selected' : ''}>zlib</option>
                        <option value="base64" ${cfg.protocol && cfg.protocol.payload_encoding === 'base64' ? 'selected' : ''}>base64</option>
                        <option value="randomxor" ${cfg.protocol && cfg.protocol.payload_encoding === 'randomxor' ? 'selected' : ''}>randomxor</option>
                        <option value="polynomial" ${cfg.protocol && cfg.protocol.payload_encoding === 'polynomial' ? 'selected' : ''}>polynomial</option>
                    </select>
                </label>
            </div>
            <div class="settings-group">
                <h3>Appearance</h3>
                <label>Theme
                    <select id="cfg-theme">
                        <option value="light" ${theme === 'light' ? 'selected' : ''}>Light</option>
                        <option value="dark" ${theme === 'dark' ? 'selected' : ''}>Dark</option>
                    </select>
                </label>
            </div>
        </div>
    `;
};

const app = {
    config: window.RFMP_CONFIG || {
        apiUrl: inferredApiUrl,
        wsUrl: inferredWsUrl
    },
    state: {
        callsign: '',
        ssid: 0,
        nickname: '',
        currentChannel: 'general',
        messages: [],
        messageIds: new Set(),  // O(1) deduplication lookup
        nodes: [],
        channels: {},
        channelOrder: [],
        channelUnread: {},
        replyTo: null,
        connected: false,
        hasConnectedBefore: false,  // Track first connect vs reconnect
        reconnectTimeout: null,      // Prevent stacking reconnect attempts
        radioConnected: null,         // null=unknown, true=KISS TNC up, false=down
        hasMore: true                 // Whether more older messages exist for pagination
    },
    // Map temporary client-side IDs to pending message info
    pendingMessages: {},
    ws: null,
    elements: {}
};

// Initialize app when DOM is ready
document.addEventListener('DOMContentLoaded', () => {
    initializeElements();
    setupEventListeners();
    initializeTheme();

    // Prompt for a session nickname
    if (app.state.nickname) {
        startApp();
    } else {
        showUsernameModal();
    }
});

// Initialize DOM element references
function initializeElements() {
    app.elements = {
        // Modals
        usernameModal: document.getElementById('usernameModal'),
        usernameInput: document.getElementById('usernameInput'),
        startBtn: document.getElementById('startBtn'),
        generateNickBtn: document.getElementById('generateNickBtn'),

        // App container
        app: document.getElementById('app'),
        appVersion: document.getElementById('appVersion'),

        // Header
        menuBtn: document.getElementById('menuBtn'),
        themeBtn: document.getElementById('themeBtn'),
        themeIcon: document.getElementById('themeIcon'),

        // Settings modal

        // Sidebar
        sidebar: document.getElementById('sidebar'),
        sidebarThemeBtn: document.getElementById('sidebarThemeBtn'),
        sidebarThemeIcon: document.getElementById('sidebarThemeIcon'),
        closeSidebar: document.getElementById('closeSidebar'),
        sidebarOverlay: document.getElementById('sidebarOverlay'),
        userName: document.getElementById('userName'),
        connectionStatus: document.getElementById('connectionStatus'),
        connectionText: document.getElementById('connectionText'),
        radioStatus: document.getElementById('radioStatus'),
        radioStatusText: document.getElementById('radioStatusText'),
        channelsList: document.getElementById('channelsList'),
        addChannelBtn: document.getElementById('addChannelBtn'),
        newChannelRow: document.getElementById('newChannelRow'),
        newChannelInput: document.getElementById('newChannelInput'),
        createChannelBtn: document.getElementById('createChannelBtn'),
        cancelCreateBtn: document.getElementById('cancelCreateBtn'),
        totalMessages: document.getElementById('totalMessages'),
        activeNodes: document.getElementById('activeNodes'),

        // Main content
        currentChannel: document.getElementById('currentChannel'),
        composeBox: document.getElementById('composeBox'),
        replyToBox: document.getElementById('replyToBox'),
        replyToUser: document.getElementById('replyToUser'),
        cancelReplyBtn: document.getElementById('cancelReplyBtn'),
        messageInput: document.getElementById('messageInput'),
        charCount: document.getElementById('charCount'),
        sendBtn: document.getElementById('sendBtn'),
        timeline: document.getElementById('timeline'),
        loadingSpinner: document.getElementById('loadingSpinner'),
        loadMoreContainer: document.getElementById('loadMoreContainer'),
        loadMoreBtn: document.getElementById('loadMoreBtn'),

        // Toast
        toast: document.getElementById('toastContainer'),

        // Settings
        settingsBtn: document.getElementById('settingsBtn'),
        settingsModal: document.getElementById('settingsModal'),
        closeSettingsBtn: document.getElementById('closeSettingsBtn'),
        settingsBody: document.getElementById('settingsBody'),
        settingsVersion: document.getElementById('settingsVersion'),
        settingsSaveBtn: document.getElementById('settingsSaveBtn'),
        settingsUpdateBtn: document.getElementById('settingsUpdateBtn')
    };

}

// Render channels list from `app.state.channels`
function renderChannels() {
    const list = app.elements.channelsList;
    if (!list) return;

    list.innerHTML = '';

    // Build ordered list: use persisted `channelOrder` (activity-driven), include any missing channels
    const known = Object.keys(app.state.channels || {});
    const order = Array.isArray(app.state.channelOrder) ? app.state.channelOrder.slice() : [];

    // Ensure all known channels are present in order; append any missing
    known.forEach(n => {
        if (!order.includes(n)) order.push(n);
    });

    // Only show channels from API (no hardcoded defaults)
    const channelNames = order.length ? order : [];

    channelNames.forEach(name => {
        const btn = document.createElement('button');
        btn.className = 'channel-btn' + (name === app.state.currentChannel ? ' active' : '');
        btn.dataset.channel = name;

        const unread = app.state.channelUnread && app.state.channelUnread[name] ? app.state.channelUnread[name] : 0;
        const isCurrent = name === app.state.currentChannel;
        // Only show badge for channels NOT currently viewed that have unread messages
        const showBadge = !isCurrent && unread > 0;

        const channelData = app.state.channels[name] || {};
        const messageCount = channelData.message_count || 0;
        const canDelete = messageCount === 0;

        btn.innerHTML = `
            <svg class="icon icon-sm"><use href="#icon-hash"/></svg>
            <span>${escapeHtml(name)}</span>
            ${showBadge ? `<span class="channel-badge">${unread}</span>` : ''}
            ${canDelete ? `<span class="channel-delete" title="Delete channel">&times;</span>` : ''}
        `;

        if (canDelete) {
            const delBtn = btn.querySelector('.channel-delete');
            delBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                deleteChannel(name);
            });
        }

        list.appendChild(btn);
    });
}

function saveChannelOrder() {
    // Channel order stored in app.state only (no persistence)
}

function saveUnreadCounts() {
    // Unread counts stored in app.state only (no persistence)
}

function moveChannelToFront(name) {
    if (!name) return;
    app.state.channelOrder = app.state.channelOrder || [];
    const idx = app.state.channelOrder.indexOf(name);
    if (idx !== -1) app.state.channelOrder.splice(idx, 1);
    app.state.channelOrder.unshift(name);
    saveChannelOrder();
}

function incrementUnread(name) {
    if (!name) return;
    app.state.channelUnread = app.state.channelUnread || {};
    app.state.channelUnread[name] = (app.state.channelUnread[name] || 0) + 1;
    saveUnreadCounts();
    const btn = document.querySelector(`.channel-btn[data-channel="${name}"]`);
    if (btn) {
        let badge = btn.querySelector('.channel-badge');
        if (!badge) {
            badge = document.createElement('span');
            badge.className = 'channel-badge';
            btn.appendChild(badge);
        }
        badge.textContent = app.state.channelUnread[name];
    }
}

function clearUnread(name) {
    if (!name) return;
    app.state.channelUnread = app.state.channelUnread || {};
    if (!app.state.channelUnread[name]) return;
    app.state.channelUnread[name] = 0;
    saveUnreadCounts();
    const btn = document.querySelector(`.channel-btn[data-channel="${name}"]`);
    if (btn) {
        const badge = btn.querySelector('.channel-badge');
        if (badge) badge.remove();
    }
}

// Create or join a channel from the sidebar input
async function handleCreateChannel() {
    const input = app.elements.newChannelInput;
    if (!input) return;

    let name = (input.value || '').trim().toLowerCase();
    if (!name) return;

    if (!/^[a-z0-9_-]{1,20}$/.test(name)) {
        showToast('Invalid channel name (a-z,0-9,_,-)');
        return;
    }

    try {
        await apiCall('/channels', {
            method: 'POST',
            body: JSON.stringify({ name })
        });
    } catch (e) {
        console.warn('Channel create API failed, falling back to local addition');
    }

    app.state.channels = app.state.channels || {};
    if (!app.state.channels[name]) {
        app.state.channels[name] = { name, message_count: 0 };
    }
    // Move to front of ordering and render
    moveChannelToFront(name);
    renderChannels();

    // Switch to the newly created channel
    const btn = document.querySelector(`.channel-btn[data-channel="${name}"]`);
    if (btn) btn.click();

    input.value = '';
    showToast(`Joined #${name}`);
}

async function deleteChannel(name) {
    try {
        const resp = await fetch(`${app.config.apiUrl}/channels/${encodeURIComponent(name)}`, { method: 'DELETE' });
        if (resp.status === 409) {
            showToast('Cannot delete channel with messages');
            return;
        }
        if (!resp.ok && resp.status !== 404) {
            showToast('Failed to delete channel');
            return;
        }
    } catch (e) {
        showToast('Network error');
        return;
    }

    delete app.state.channels[name];
    app.state.channelOrder = (app.state.channelOrder || []).filter(n => n !== name);
    saveChannelOrder();

    if (app.state.currentChannel === name) {
        app.state.currentChannel = app.state.channelOrder[0] || 'general';
        app.elements.currentChannel.textContent = app.state.currentChannel;
        loadMessages();
    }

    renderChannels();
    showToast(`Deleted #${name}`);
}

// Setup event listeners
function setupEventListeners() {
    // Username modal
    app.elements.usernameInput.addEventListener('input', handleUsernameInput);
    app.elements.startBtn.addEventListener('click', handleStartApp);
    app.elements.generateNickBtn.addEventListener('click', () => {
        app.elements.usernameInput.value = generateRandomNickname();
        handleUsernameInput();
    });
    app.elements.usernameInput.addEventListener('keypress', (e) => {
        if (e.key === 'Enter' && !app.elements.startBtn.disabled) {
            handleStartApp();
        }
    });

    // Mobile menu
    app.elements.menuBtn.addEventListener('click', toggleSidebar);
    app.elements.closeSidebar.addEventListener('click', toggleSidebar);
    app.elements.sidebarOverlay.addEventListener('click', toggleSidebar);

    // Theme toggle (settings modal only - removed from header/sidebar)
    if (app.elements.themeBtn) {
        app.elements.themeBtn.addEventListener('click', toggleTheme);
    }
    if (app.elements.sidebarThemeBtn) {
        app.elements.sidebarThemeBtn.addEventListener('click', toggleTheme);
    }

    // Channel switching
    app.elements.channelsList.addEventListener('click', handleChannelSwitch);

    // Channel creation handlers (if present in DOM)
    if (app.elements.addChannelBtn) {
        app.elements.addChannelBtn.addEventListener('click', () => {
            if (!app.elements.newChannelRow) return;
            app.elements.newChannelRow.style.display = 'block';
            if (app.elements.newChannelInput) app.elements.newChannelInput.focus();
        });
    }

    if (app.elements.cancelCreateBtn) {
        app.elements.cancelCreateBtn.addEventListener('click', () => {
            if (!app.elements.newChannelRow) return;
            app.elements.newChannelRow.style.display = 'none';
            if (app.elements.newChannelInput) app.elements.newChannelInput.value = '';
        });
    }

    if (app.elements.createChannelBtn) {
        app.elements.createChannelBtn.addEventListener('click', () => {
            handleCreateChannel();
            if (app.elements.newChannelRow) app.elements.newChannelRow.style.display = 'none';
        });
    }

    if (app.elements.newChannelInput) {
        app.elements.newChannelInput.addEventListener('keypress', (e) => {
            if (e.key === 'Enter') {
                handleCreateChannel();
                if (app.elements.newChannelRow) app.elements.newChannelRow.style.display = 'none';
            }
        });
    }

    // Settings
    if (app.elements.settingsBtn) {
        app.elements.settingsBtn.addEventListener('click', openSettings);
    }
    if (app.elements.closeSettingsBtn) {
        app.elements.closeSettingsBtn.addEventListener('click', closeSettings);
    }
    if (app.elements.settingsSaveBtn) {
        app.elements.settingsSaveBtn.addEventListener('click', saveSettings);
    }
    if (app.elements.settingsUpdateBtn) {
        app.elements.settingsUpdateBtn.addEventListener('click', checkForUpdate);
    }
    

    // Message composition
    app.elements.messageInput.addEventListener('input', handleMessageInput);
    app.elements.messageInput.addEventListener('keydown', handleMessageKeydown);
    app.elements.sendBtn.addEventListener('click', sendMessage);
    app.elements.cancelReplyBtn.addEventListener('click', cancelReply);

    // Load more messages (pagination)
    if (app.elements.loadMoreBtn) {
        app.elements.loadMoreBtn.addEventListener('click', loadMoreMessages);
    }

    // Auto-resize textarea
    app.elements.messageInput.addEventListener('input', () => {
        app.elements.messageInput.style.height = 'auto';
        app.elements.messageInput.style.height = app.elements.messageInput.scrollHeight + 'px';
    });
}

// Random name generator — small list of amateur-radio-style callsigns
// that are easy to read over the air. User can also type a custom nickname.
const randomNicknames = [
    // Predator names
    'Bear', 'Boar', 'Bull', 'Cheetah', 'Cobra', 'Cougar', 'Croc', 'Eagle', 'Falcon', 'Grizzly',
    'Hawk', 'Hippo', 'Hyena', 'Jackal', 'Jaguar', 'Kestrel', 'Leopard', 'Lion', 'Lynx', 'Mantis',
    'Orca', 'Panther', 'Python', 'Ram', 'Raptor', 'Raven', 'Rhino', 'Shark', 'Stag', 'Stingray',
    'Talon', 'Tiger', 'Viper', 'Wolf',
    // Tactical/ops code names
    'Ace', 'Arrow', 'Beacon', 'Bishop', 'Blade', 'Bolt', 'Chipper', 'Dagger', 'Flank', 'Flare',
    'Ghost', 'Goose', 'Guardian', 'Havoc', 'Hollywood', 'Hunter', 'Iceman', 'Jester', 'Joker', 'Keeper',
    'King', 'Knight', 'Lance', 'Maverick', 'Onyx', 'Patrol', 'Pawn', 'Phantom', 'Point',
    'Ranger', 'Razor', 'Reaper', 'Recon', 'Rogue', 'Rook', 'Saber', 'Scout', 'Sentinel', 'Sentry',
    'Shadow', 'Slider', 'Spark', 'Specter', 'Stryker', 'Sundown', 'Tracker', 'Trump', 'Vanguard', 'Vector',
    'Warden', 'Watchman', 'Wildcard', 'Wraith',
    // Weather/atmospheric
    'Arctic', 'Aurora', 'Avalanche', 'Blaze', 'Blizzard', 'Cyclone', 'Ember', 'Frost', 'Gale', 'Glacier',
    'Hurricane', 'Iceberg', 'Kelvin', 'Lightning', 'Polar', 'Storm', 'Surge', 'Tempest', 'Thunder', 'Tundra',
    'Twister', 'Typhoon', 'Vortex', 'Zero',
    // Terrain
    'Ash', 'Basin', 'Canyon', 'Cliff', 'Crag', 'Crater', 'Cypress', 'Gorge', 'Lava', 'Magma',
    'Mesa', 'Obsidian', 'Peak', 'Ravine', 'Ridge', 'Slate', 'Spire', 'Summit', 'Tor', 'Valley',
    'Volcano',
    // Celestial
    'Aether', 'Asteroid', 'Astral', 'Comet', 'Cosmic', 'Eclipse', 'Galaxy', 'Horizon', 'Lunar', 'Lyra',
    'Meteor', 'Nadir', 'Nebula', 'Nova', 'Orbit', 'Orion', 'Phoenix', 'Pulsar', 'Quasar', 'Solar',
    'Solaris', 'Stellar', 'Supernova', 'Void', 'Zenith',
    // Tech/Signal
    'Apex', 'Cipher', 'Flux', 'Neon', 'Prism', 'Pulse', 'Radar', 'Sonic', 'Volt',
    // Mythic/Legendary
    'Atlas', 'Chimera', 'Griffin', 'Hydra', 'Oracle', 'Rune', 'Titan', 'Valkyrie',
];

function randomChoice(arr) {
    if (!arr.length) return undefined;
    if (arr.length === 1) return arr[0];

    // Create a bitmask covering the range [0, arr.length - 1]
    const maxIndex = arr.length - 1;
    const bitsNeeded = Math.ceil(Math.log2(arr.length));
    const mask = (1 << bitsNeeded) - 1;

    const buffer = new Uint32Array(1);
    let randomIndex;

    // Rejection sampling prevents bias toward lower indices
    do {
        crypto.getRandomValues(buffer);
        randomIndex = buffer[0] & mask;
    } while (randomIndex > maxIndex);

    return arr[randomIndex];
}

function generateRandomNickname() {
    return randomChoice(randomNicknames);
}

// Username modal handlers
function showUsernameModal() {
    app.elements.usernameModal.classList.add('active');
    app.elements.usernameInput.focus();
    // Always enable button based on current input value
    const nick = app.elements.usernameInput.value.trim();
    app.elements.startBtn.disabled = nick.length === 0;
}

function handleUsernameInput() {
    const nick = app.elements.usernameInput.value.trim();
    // Nickname: any non-empty string (transient)
    app.elements.startBtn.disabled = nick.length === 0;
}

function handleStartApp() {
    const nick = app.elements.usernameInput.value.trim();
    if (!nick) return;
    app.state.nickname = nick;
    // Nickname stored in app.state only (no persistence)
    app.elements.usernameModal.classList.remove('active');
    startApp();
}

// Initialize and start the main app
async function startApp() {
    app.elements.app.classList.remove('hidden');

    // Display session nickname in sidebar
    const nick = app.state.nickname || 'Anonymous';
    app.elements.userName.textContent = nick;
    const avatar = document.getElementById('userAvatar');
    if (avatar) avatar.textContent = nick.charAt(0).toUpperCase();

    // Initialize WebSocket connection
    connectWebSocket();

    // Load initial data
    loadMessages();
    loadChannels();
    loadNodes();
    loadVersion();
    initialStatsLoad();
    
    // Get initial stats immediately (don't wait for 30-second interval)
    updateStats();

    // Refresh data periodically
    setInterval(updateStats, 30000); // Every 30 seconds
}

// WebSocket connection
function connectWebSocket() {
    // Clear any pending reconnect to prevent stacking
    if (app.state.reconnectTimeout) {
        clearTimeout(app.state.reconnectTimeout);
        app.state.reconnectTimeout = null;
    }

    updateConnectionStatus('connecting');

    try {
        app.ws = new WebSocket(app.config.wsUrl);

        app.ws.onopen = () => {
            console.log('WebSocket connected');
            updateConnectionStatus('connected');
            // Only show toast on first connect, not reconnects
            if (!app.state.hasConnectedBefore) {
                showToast('Connected to RFMP network');
                app.state.hasConnectedBefore = true;
            }
        };

        app.ws.onmessage = (event) => {
            try {
                const data = JSON.parse(event.data);
                handleWebSocketMessage(data);
            } catch (e) {
                console.log('Received non-JSON message:', event.data);
            }
        };

        app.ws.onerror = (error) => {
            console.error('WebSocket error:', error);
            updateConnectionStatus('error');
        };

        app.ws.onclose = (event) => {
            console.log('WebSocket disconnected, code:', event.code, 'reason:', event.reason);
            updateConnectionStatus('disconnected');
            // Schedule reconnect (prevent stacking with timeout tracking)
            app.state.reconnectTimeout = setTimeout(connectWebSocket, 5000);
        };
    } catch (error) {
        console.error('Failed to connect WebSocket:', error);
        updateConnectionStatus('error');
        // Schedule reconnect on error too
        app.state.reconnectTimeout = setTimeout(connectWebSocket, 5000);
    }
}

function handleWebSocketMessage(data) {
    if (data.type === 'message') {
        // New message received
        const message = data.data;
        // If this message is for a channel we don't yet have, add it to sidebar
        if (message.channel && !app.state.channels[message.channel]) {
            app.state.channels[message.channel] = { name: message.channel, message_count: 0 };
            // Add to front of order
            moveChannelToFront(message.channel);
            renderChannels();
        } else if (message.channel) {
            moveChannelToFront(message.channel);
        }


        // Deduplicate: O(1) lookup using Set
        if (app.state.messageIds.has(message.id)) {
            // Already counted — sync DOM from state without incrementing
            updateChannelCount(message.channel, (app.state.channels[message.channel] || {}).message_count || 0);
            return;
        }

        // Check if this is a message we sent optimistically (match by body+channel+author)
        for (const [tempId, pending] of Object.entries(app.state.pendingMessages || {})) {
            if (pending.body === message.body && pending.channel === message.channel && pending.author === (message.author || '')) {
                // Reconcile: swap temp ID for real ID
                const idx = app.state.messages.findIndex(m => m.id === tempId);
                if (idx !== -1) {
                    app.state.messages[idx] = message;
                    app.state.messageIds.delete(tempId);
                    app.state.messageIds.add(message.id);
                    const el = document.querySelector(`.message[data-message-id="${tempId}"]`);
                    if (el) {
                        const newEl = createMessageElement(message);
                        newEl.classList.add('highlight');
                        el.replaceWith(newEl);
                    }
                } else {
                    app.state.messageIds.add(message.id);
                }
                delete app.state.pendingMessages[tempId];
                updateChannelCount(message.channel);
                return;
            }
        }

        // Only process messages for the current channel to avoid polluting state
        if (message.channel !== app.state.currentChannel) {
            // Update channel metadata (count, unread) but don't add to message list
            if (message.channel) {
                incrementUnread(message.channel);
                updateChannelCount(message.channel);
            }
            return;
        }

        // If message lacks author but we might have it on server, try to fetch the stored message
        const ensureAndDisplay = async (msg) => {
            let m = msg;
            if (!m.author) {
                try {
                    const fetched = await apiCall(`/messages/${encodeURIComponent(m.id)}`);
                    if (fetched && fetched.id) {
                        m = fetched;
                    }
                } catch (e) {
                    // ignore fetch errors, proceed with original
                }
            }

            // Check for duplicates before adding
            if (app.state.messageIds.has(m.id)) {
                return;
            }

            // Add to local state (keep sorted by timestamp newest first)
            // Find correct position based on timestamp
            const msgTime = parseTimestamp(m.timestamp).getTime();
            let insertIndex = app.state.messages.findIndex(existingMsg => {
                const existingTime = parseTimestamp(existingMsg.timestamp).getTime();
                return existingTime < msgTime; // Insert before older messages
            });
            
            // If not found (all messages are older), append to end
            if (insertIndex === -1) {
                insertIndex = app.state.messages.length;
            }
            
            app.state.messages.splice(insertIndex, 0, m);
            app.state.messageIds.add(m.id);

            // Cap messages to prevent memory leak
            if (app.state.messages.length > MAX_MESSAGES) {
                const removed = app.state.messages.splice(MAX_MESSAGES);
                removed.forEach(msg => app.state.messageIds.delete(msg.id));
            }

            // Insert at correct position in DOM based on timestamp
            insertMessageAtPosition(m, insertIndex);
            updateStats();
            clearUnread(m.channel);
            updateChannelCount(m.channel);
        };

        ensureAndDisplay(message);
    }
}

function updateConnectionStatus(status) {
    const statusElement = app.elements.connectionStatus;
    const textElement = app.elements.connectionText;

    statusElement.className = 'status-indicator';

    switch (status) {
        case 'connected':
            app.state.connected = true;
            statusElement.classList.add('connected');
            textElement.textContent = 'WS';
            break;
        case 'connecting':
            app.state.connected = false;
            statusElement.classList.add('connecting');
            textElement.textContent = 'WS';
            break;
        default:
            app.state.connected = false;
            textElement.textContent = 'WS';
    }
}

function updateRadioStatus(connected) {
    const statusElement = app.elements.radioStatus;
    const textElement = app.elements.radioStatusText;
    
    statusElement.className = 'status-indicator';
    
    if (connected) {
        statusElement.classList.add('connected');
        textElement.textContent = 'Modem';
    } else {
        statusElement.classList.remove('connected');
        textElement.textContent = 'Modem';
    }
}

// API calls
async function apiCall(endpoint, options = {}) {
    try {
        const response = await fetch(`${app.config.apiUrl}${endpoint}`, {
            ...options,
            headers: {
                'Content-Type': 'application/json',
                ...options.headers
            }
        });

        if (!response.ok) {
            throw new Error(`API error: ${response.status}`);
        }

        return await response.json();
    } catch (error) {
        console.error('API call failed:', error);
        if (!options.silent) {
            showToast('Network error. Please try again.');
        }
        throw error;
    }
}

// Load messages. When `before` is provided, performs keyset/pagination fetch
// of messages older than the given cursor. When `append` is true, appends to
// existing timeline instead of replacing it.
async function loadMessages(before = '', append = false) {
    app.elements.loadingSpinner.classList.remove('hidden');

    try {
        const params = new URLSearchParams();
        params.set('channel', app.state.currentChannel);
        params.set('limit', '50');
        if (before) params.set('before', before);

        const messages = await apiCall(`/messages?${params.toString()}`);

        if (append) {
            // Add newly loaded messages to state (dedup via Set)
            const newCount = messages.filter(m => !app.state.messageIds.has(m.id)).length;
            messages.forEach(m => app.state.messageIds.add(m.id));
            appendOlderMessages(messages);
            app.state.hasMore = newCount > 0;
        } else {
            app.state.messages = messages;
            app.state.messageIds = new Set(messages.map(m => m.id));
            renderMessages();
            app.state.hasMore = messages.length === 50;
        }
    } catch (error) {
        console.error('Failed to load messages:', error);
    } finally {
        app.elements.loadingSpinner.classList.add('hidden');
    }

    // Show/hide load more container based on hasMore
    if (app.elements.loadMoreContainer) {
        if (app.state.hasMore) {
            app.elements.loadMoreContainer.style.display = 'block';
        } else {
            app.elements.loadMoreContainer.style.display = 'none';
        }
    }
}

// Load more older messages (pagination / infinite scroll).
async function loadMoreMessages() {
    const messages = app.state.messages;
    if (messages.length === 0) return;

    // Find the oldest message by timestamp to use as cursor
    const sorted = [...messages].sort((a, b) => {
        const ta = parseTimestamp(a.timestamp).getTime();
        const tb = parseTimestamp(b.timestamp).getTime();
        return ta - tb; // oldest first
    });
    const oldest = sorted[0];
    if (!oldest) return;

    const cursor = `${oldest.timestamp}:${oldest.id}`;
    await loadMessages(cursor, true);
}

// Load channels
async function loadChannels() {
    try {
        const channels = await apiCall('/channels', { silent: true });
        app.state.channels = {};
        channels.forEach(channel => {
            app.state.channels[channel.name] = channel;
            updateChannelCount(channel.name, channel.message_count);
        });
        // If API returns empty list, clear channel state (e.g., after DB wipe)
        if (channels.length === 0) {
            app.state.channelOrder = [];
            app.state.channelUnread = {};
        } else {
            // If no persisted order, initialize with most-active (by message_count)
            const names = Object.keys(app.state.channels);
            if (!app.state.channelOrder || app.state.channelOrder.length === 0) {
                names.sort((a, b) => {
                    const ca = app.state.channels[a] && app.state.channels[a].message_count ? app.state.channels[a].message_count : 0;
                    const cb = app.state.channels[b] && app.state.channels[b].message_count ? app.state.channels[b].message_count : 0;
                    return cb - ca;
                });
                app.state.channelOrder = names;
                saveChannelOrder();
            }
        }
        // Render the sidebar list from the loaded channels
        renderChannels();
    } catch (error) {
        console.error('Failed to load channels:', error);
        // Don't render fallback channels on error - show empty list
        app.state.channels = {};
        renderChannels();
    }
}

// Load nodes - uses same 1-hour window as /status stats.active_nodes
async function loadNodes() {
    try {
        const nodes = await apiCall('/nodes?active_hours=1', { silent: true });
        app.state.nodes = nodes;
        app.elements.activeNodes.textContent = nodes.length;
    } catch (error) {
        console.error('Failed to load nodes:', error);
    }
}

// Also ensure initial stats load uses the same node count
async function initialStatsLoad() {
    try {
        const status = await apiCall('/status', { silent: true });
        if (status.stats) {
            app.elements.totalMessages.textContent = status.stats.message_count || 0;
            app.elements.activeNodes.textContent = status.stats.active_nodes || 0;
        }
        if (typeof status.connected_to_kiss === 'boolean') {
            app.state.radioConnected = status.connected_to_kiss;
            updateRadioStatus(status.connected_to_kiss);
        }
    } catch (error) {
        console.error('Failed to load initial stats:', error);
    }
}

async function loadVersion() {
    try {
        const data = await apiCall('/version', { silent: true });
        if (data && data.version) {
            // API returns "v0.5.6" already, don't add another "v"
            app.elements.settingsVersion.textContent = data.version;
        }
    } catch (error) {
        console.error('Failed to load version:', error);
    }
}

// Update stats
async function updateStats() {
    try {
        const status = await apiCall('/status', { silent: true });
        if (status.stats) {
            app.elements.totalMessages.textContent = status.stats.message_count || 0;
            app.elements.activeNodes.textContent = status.stats.active_nodes || 0;
        }
        // Update radio (KISS TNC) status from API
        if (typeof status.connected_to_kiss === 'boolean') {
            app.state.radioConnected = status.connected_to_kiss;
            updateRadioStatus(status.connected_to_kiss);
        }
    } catch (error) {
        console.error('Failed to update stats:', error);
    }
}

// sortMessagesByTimestamp returns a new array sorted by timestamp (newest first).
function sortMessagesByTimestamp(messages) {
    return [...messages].sort((a, b) => {
        const ta = parseTimestamp(a.timestamp).getTime();
        const tb = parseTimestamp(b.timestamp).getTime();
        return tb - ta; // newest first
    });
}

// Render messages — full clear-and-redraw for initial load / channel switch.
// New WebSocket messages are added incrementally via prependMessage();
// older-page messages are appended via appendOlderMessages().
function renderMessages() {
    const timeline = app.elements.timeline;

    // Always clear on full render so switching channels doesn't leave
    // stale messages from the previous channel in the DOM.
    timeline.innerHTML = '';

    if (app.state.messages.length === 0) {
        timeline.innerHTML = `
            <div class="no-messages">
                <p>No messages yet in #${app.state.currentChannel}</p>
                <p>Be the first to post!</p>
            </div>
        `;
        return;
    }

    // Sort by timestamp (newest first) before rendering
    const sorted = sortMessagesByTimestamp(app.state.messages);
    sorted.forEach(message => {
        const messageEl = createMessageElement(message);
        timeline.appendChild(messageEl);
    });
}

// Prepend new message to timeline — used for incremental rendering of new
// WebSocket messages so we don't re-render the entire list.
function prependMessage(message) {
    const messageEl = createMessageElement(message);
    messageEl.classList.add('highlight');

    const timeline = app.elements.timeline;

    // Remove no-messages placeholder if it exists
    const noMessages = timeline.querySelector('.no-messages');
    if (noMessages) {
        noMessages.remove();
    }

    // Insert at top of timeline (newest first)
    const firstMessage = timeline.querySelector('.message');
    if (firstMessage) {
        timeline.insertBefore(messageEl, firstMessage);
    } else {
        timeline.appendChild(messageEl);
    }
}

// Insert message at a specific position in the timeline.
// index 0 = top (newest), index N-1 = bottom (oldest)
function insertMessageAtPosition(message, index) {
    const messageEl = createMessageElement(message);
    messageEl.classList.add('highlight');

    const timeline = app.elements.timeline;

    // Remove no-messages placeholder if it exists
    const noMessages = timeline.querySelector('.no-messages');
    if (noMessages) {
        noMessages.remove();
    }

    // Get all current message elements
    const messageEls = Array.from(timeline.querySelectorAll('.message'));

    if (messageEls.length === 0) {
        // No messages yet, just append
        timeline.appendChild(messageEl);
        return;
    }

    // Calculate the target position
    // index 0 = before first message (top)
    // index N = after last message (bottom)
    if (index <= 0) {
        // Insert at top
        timeline.insertBefore(messageEl, messageEls[0]);
    } else if (index >= messageEls.length) {
        // Insert at bottom
        timeline.appendChild(messageEl);
    } else {
        // Insert at specific position
        timeline.insertBefore(messageEl, messageEls[index]);
    }
}

// Append older messages below current ones (used for load-more / pagination).
// Messages are appended in timestamp order so older ones appear below newer ones.
function appendOlderMessages(messages) {
    if (!messages || messages.length === 0) return;

    const timeline = app.elements.timeline;

    // Remove no-messages placeholder if present
    const noMessages = timeline.querySelector('.no-messages');
    if (noMessages) {
        noMessages.remove();
    }

    // Sort ascending so oldest goes first when appended at bottom
    const sorted = sortMessagesByTimestamp(messages).reverse(); // oldest first for bottom append

    const renderedIds = new Set(
        Array.from(timeline.querySelectorAll('.message')).map(el => el.dataset.messageId)
    );

    for (const message of sorted) {
        if (!renderedIds.has(message.id)) {
            const messageEl = createMessageElement(message);
            timeline.appendChild(messageEl);
        }
    }
}

// Create message element
function createMessageElement(message) {
    const div = document.createElement('div');
    div.className = 'message';
    div.dataset.messageId = message.id;

    // Parse timestamp
    const time = parseTimestamp(message.timestamp);
    const timeStr = formatTime(time);
    const fullTimeStr = time.toLocaleString(undefined, {
        year: time.getFullYear() !== new Date().getFullYear() ? 'numeric' : undefined,
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit'
    });

    // Prefer server-provided author or display `from` (set by API/WS); fall back to node callsign
    const parsed = parseFromNode(message.from_node);
    const displayName = message.author || parsed[0];
    const callsign = parsed[1];

    // Build message HTML
    // Avoid showing duplicate callsign if display name equals callsign
    const authorHtml = escapeHtml(displayName);
    const callsignHtml = escapeHtml(callsign);
    const callsignSpan = (displayName && callsign && displayName !== callsign)
        ? `<span class="message-callsign">${callsignHtml}</span>`
        : '';

    let html = `
        <div class="message-header">
            <span class="message-author">${authorHtml}</span>
            ${callsignSpan}
            <span class="message-time" title="${escapeHtml(fullTimeStr)}">${timeStr}</span>
        </div>
    `;

    // Add reply-to if present: show quoted message content when available
    if (message.reply_to) {
        const replyId = message.reply_to;

        // Try to find the referenced message in local state
        const referenced = app.state.messages.find(m => m.id === replyId);

        if (referenced) {
            const refName = referenced.author || parseFromNode(referenced.from_node)[0];
            const snippet = escapeHtml(truncateText(referenced.body || '', 200));
            html += `
                <div class="message-reply-to">
                    Replying to <strong>${escapeHtml(refName)}</strong>: ${snippet}
                </div>
            `;
        } else {
            // Show a placeholder and attempt to fetch the referenced message from the server
            html += `
                <div class="message-reply-to" data-reply-id="${replyId}">
                    Replying to message ${replyId.substring(0, 8)}...
                </div>
            `;

            // Fetch referenced message asynchronously and replace the placeholder when available
            (async (container, id) => {
                try {
                    const fetched = await apiCall(`/messages/${encodeURIComponent(id)}`);
                    if (fetched && fetched.id) {
                        // Add fetched message to local cache if not already present
                        if (!app.state.messageIds.has(fetched.id)) {
                            app.state.messageIds.add(fetched.id);
                            app.state.messages.unshift(fetched);
                        }

                        const fName = fetched.author || parseFromNode(fetched.from_node)[0];
                        const fSnippet = escapeHtml(truncateText(fetched.body || '', 200));
                        const el = container.querySelector(`.message-reply-to[data-reply-id="${id}"]`);
                        if (el) {
                            el.innerHTML = `Replying to <strong>${escapeHtml(fName)}</strong>: ${fSnippet}`;
                        }
                    }
                } catch (e) {
                    // Leave the placeholder as-is on failure
                    console.error('Failed to fetch referenced message:', e);
                }
            })(div, replyId);
        }
    }

    html += `
        <div class="message-body">${escapeHtml(message.body)}</div>
        <div class="message-actions">
            <button class="message-action" data-reply-id="${message.id}">
                <svg class="icon icon-sm"><use href="#icon-reply"/></svg>
                Reply
            </button>
        </div>
    `;

    div.innerHTML = html;

    // Attach reply handler safely (avoid inline JS with untrusted nicknames)
    const replyBtn = div.querySelector('.message-action');
    if (replyBtn) {
        replyBtn.addEventListener('click', () => replyToMessage(message.id, displayName));
    }

    return div;
}

// Prepend new message to timeline
// Parse from_node to get display name and callsign
function parseFromNode(fromNode) {
    // The daemon sends messages in the format "CALLSIGN" or "CALLSIGN-SSID"
    // We just display the callsign as both name and callsign
    return [fromNode, fromNode];
}

// Channel switching
function handleChannelSwitch(event) {
    const button = event.target.closest('.channel-btn');
    if (!button) return;

    const channel = button.dataset.channel;
    if (channel === app.state.currentChannel) return;

    // Update active state
    document.querySelectorAll('.channel-btn').forEach(btn => {
        btn.classList.remove('active');
    });
    button.classList.add('active');

    // Switch channel
    app.state.currentChannel = channel;
    app.elements.currentChannel.textContent = channel;

    // Load messages for new channel
    loadMessages();

    // Clear unread for this channel
    clearUnread(channel);

    // Close sidebar on mobile
    if (window.innerWidth < 768) {
        toggleSidebar();
    }
}

// Update channel message count.
// app.state.channels[channel].message_count is the single source of truth.
// When `count` is provided we set it (e.g. from the /channels API); otherwise
// we increment by one (a genuinely new message arrived). The DOM badge is
// always derived from state so it can never drift from the stored value.
function updateChannelCount(channel, count) {
    if (!channel) return;
    app.state.channels = app.state.channels || {};
    if (!app.state.channels[channel]) {
        app.state.channels[channel] = { name: channel, message_count: 0 };
    }
    if (count !== undefined) {
        app.state.channels[channel].message_count = count;
    } else {
        app.state.channels[channel].message_count = (app.state.channels[channel].message_count || 0) + 1;
    }
    const countEl = document.getElementById(`count-${channel}`);
    if (countEl) {
        countEl.textContent = app.state.channels[channel].message_count;
    }
}

// Message composition
function handleMessageInput() {
    const text = app.elements.messageInput.value;
    const length = text.length;

    app.elements.charCount.textContent = `${length}/10000`;

    app.elements.charCount.classList.remove('warning', 'danger', 'idle');
    if (length === 0) {
        app.elements.charCount.classList.add('idle');
    } else if (length > 9500) {
        app.elements.charCount.classList.add('danger');
    } else if (length > 8000) {
        app.elements.charCount.classList.add('warning');
    }

    app.elements.sendBtn.disabled = length === 0 || length > 10000;
}

function handleMessageKeydown(event) {
    if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault();
        if (!app.elements.sendBtn.disabled) {
            sendMessage();
        }
    }
}

// Send message
async function sendMessage() {
    const body = app.elements.messageInput.value.trim();
    if (!body) return;

    // Disable send button
    app.elements.sendBtn.disabled = true;

    try {
        // Optimistic UI: create a temporary message immediately
        const tempId = 'tmp-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2,8);
        const tempMessage = {
            id: tempId,
            from_node: app.state.callsign || '',
            author: app.state.nickname || app.state.callsign || '',
            timestamp: new Date().toISOString(),
            channel: app.state.currentChannel,
            reply_to: app.state.replyTo,
            body: body,
            transmitted_at: null,
            received_at: null
        };

        // Store pending info so we can reconcile later
        app.state.pendingMessages = app.state.pendingMessages || {};
        app.state.pendingMessages[tempId] = { body: body, channel: tempMessage.channel, author: tempMessage.author };

        // Show optimistic message in the UI
        try {
            app.state.messages.unshift(tempMessage);
            app.state.messageIds.add(tempId);
            prependMessage(tempMessage);
        } catch (e) {
            console.error('Failed to show optimistic message:', e);
        }

        // Ensure channel exists and is active
        if (tempMessage.channel && !app.state.channels[tempMessage.channel]) {
            app.state.channels[tempMessage.channel] = { name: tempMessage.channel, message_count: 0 };
        }
        if (tempMessage.channel) {
            moveChannelToFront(tempMessage.channel);
            if (tempMessage.channel === app.state.currentChannel) clearUnread(tempMessage.channel);
        }

        // Send to server
        const message = await apiCall('/messages', {
            method: 'POST',
            body: JSON.stringify({
                channel: tempMessage.channel,
                body: body,
                reply_to: tempMessage.reply_to,
                author: tempMessage.author || null
            })
        });

        // Reconcile optimistic message with server-assigned message
        if (message && message.id) {
            // Find the optimistic message element by tempId in state
            const idx = app.state.messages.findIndex(m => m.id === tempId);
            if (idx !== -1) {
                // Replace the temp message object with the server message
                app.state.messages[idx] = message;
                // Update messageIds Set: remove temp ID, add real ID for deduplication
                app.state.messageIds.delete(tempId);
                app.state.messageIds.add(message.id);

                // Replace DOM node: find element with data-message-id=tempId
                const el = document.querySelector(`.message[data-message-id="${tempId}"]`);
                if (el) {
                    const newEl = createMessageElement(message);
                    newEl.classList.add('highlight');
                    el.replaceWith(newEl);
                }
            } else if (!app.state.messageIds.has(message.id)) {
                // If not found and not already reconciled via WebSocket, add
                if (message.channel === app.state.currentChannel) {
                    app.state.messages.unshift(message);
                    app.state.messageIds.add(message.id);
                    prependMessage(message);  // Incremental render
                }
            }

            // Update channel count - only if this message is newly counted
            let countedHere = false;
            const msgIdx = app.state.messages.findIndex(m => m.id === tempId);
            if (msgIdx !== -1) {
                // We replaced an optimistic temp message with a real one
                app.state.messages[msgIdx] = message;
                app.state.messageIds.delete(tempId);
                app.state.messageIds.add(message.id);
                const el = document.querySelector(`.message[data-message-id="${tempId}"]`);
                if (el) {
                    const newEl = createMessageElement(message);
                    newEl.classList.add('highlight');
                    el.replaceWith(newEl);
                }
                countedHere = true;
            } else if (!app.state.messageIds.has(message.id)) {
                // This is a genuinely new message (no pending temp ID)
                app.state.messageIds.add(message.id);
                countedHere = true;
            }
            if (countedHere && message.channel) updateChannelCount(message.channel);

            // Clean up pending map entries that match this message
            for (const k of Object.keys(app.state.pendingMessages || {})) {
                const p = app.state.pendingMessages[k];
                if (p && p.body === message.body && p.channel === message.channel && p.author === message.author) {
                    delete app.state.pendingMessages[k];
                }
            }
        } else {
            // On failure, reload messages (server didn't return proper payload)
            await loadMessages();
            // Sync channel count DOM from state (no increment — message wasn't sent)
            const ch = app.state.channels[app.state.currentChannel] || {};
            updateChannelCount(app.state.currentChannel, ch.message_count || 0);
        }

        // Clear input
        app.elements.messageInput.value = '';
        app.elements.messageInput.style.height = 'auto';
        app.elements.charCount.textContent = '0/10000';

        // Clear reply-to
        if (app.state.replyTo) {
            cancelReply();
        }

        showToast('Message sent!');

    } catch (error) {
        console.error('Failed to send message:', error);
        showToast('Failed to send message');
    } finally {
        app.elements.sendBtn.disabled = false;
        handleMessageInput();
    }
}

// Reply functionality
function replyToMessage(messageId, author) {
    app.state.replyTo = messageId;
    app.elements.replyToUser.textContent = author;
    app.elements.replyToBox.classList.remove('hidden');
    app.elements.messageInput.focus();

    // Scroll to compose box
    app.elements.composeBox.scrollIntoView({ behavior: 'smooth', block: 'center' });
}

function cancelReply() {
    app.state.replyTo = null;
    app.elements.replyToBox.classList.add('hidden');
}

// Sidebar toggle
function toggleSidebar() {
    const isOpen = app.elements.sidebar.classList.toggle('open');
    app.elements.sidebarOverlay.classList.toggle('active', isOpen);
    document.body.style.overflow = isOpen ? 'hidden' : '';
}

// Theme management
function initializeTheme() {
    document.documentElement.setAttribute('data-theme', 'light');
    updateThemeIcon('light');
}

function toggleTheme() {
    const currentTheme = document.documentElement.getAttribute('data-theme');
    const newTheme = currentTheme === 'dark' ? 'light' : 'dark';

    document.documentElement.setAttribute('data-theme', newTheme);
    updateThemeIcon(newTheme);
}

function updateThemeIcon(theme) {
    const href = theme === 'dark' ? '#icon-sun' : '#icon-moon';
    if (app.elements.themeIcon) {
        const useEl = app.elements.themeIcon.querySelector('use');
        if (useEl) useEl.setAttribute('href', href);
    }
    if (app.elements.sidebarThemeIcon) {
        const sidebarUse = app.elements.sidebarThemeIcon.querySelector('use');
        if (sidebarUse) sidebarUse.setAttribute('href', href);
    }
}

// Toast notifications
function showToast(message, duration = 3000) {
    app.elements.toast.textContent = message;
    app.elements.toast.classList.add('show');

    setTimeout(() => {
        app.elements.toast.classList.remove('show');
    }, duration);
}

// Utility functions
function parseTimestamp(ts) {
    if (!ts) return new Date();
    if (ts instanceof Date) return ts;
    const s = String(ts).trim();

    // Numeric (ms or seconds)
    if (/^-?\d+$/.test(s)) {
        const n = Number(s);
        // If looks like seconds (10 digits), convert to ms
        if (Math.abs(n) > 1e9 && Math.abs(n) < 1e11) {
            return new Date(n * 1000);
        }
        return new Date(n);
    }

    // Match YYYYMMDDTHHMMSS.fffZ (UTC with milliseconds) — note the dot before fff
    const msRe = /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})\.(\d{3})Z$/i;
    const m = s.match(msRe);
    if (m) {
        const [, y, mo, d, hh, mm, ss, fff] = m;
        return new Date(Date.UTC(
            parseInt(y, 10),
            parseInt(mo, 10) - 1,
            parseInt(d, 10),
            parseInt(hh, 10),
            parseInt(mm, 10),
            parseInt(ss, 10),
            parseInt(fff, 10)
        ));
    }

    // Match legacy YYYYMMDDTHHMMSSZ (UTC, second precision)
    const secRe = /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z$/i;
    const secM = s.match(secRe);
    if (secM) {
        const [, y, mo, d, hh, mm, ss] = secM;
        return new Date(Date.UTC(
            parseInt(y, 10),
            parseInt(mo, 10) - 1,
            parseInt(d, 10),
            parseInt(hh, 10),
            parseInt(mm, 10),
            parseInt(ss, 10)
        ));
    }

    // Fallback to native Date
    const parsed = new Date(s);
    return isNaN(parsed.getTime()) ? new Date() : parsed;
}

function formatTime(date) {
    const now = new Date();
    const diff = now - date;

    // Future timestamp (clock skew) - show actual time in 24-hour format
    if (diff < 0) {
        return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    }

    // Less than 1 minute
    if (diff < 60000) {
        return 'Just now';
    }

    // 1 minute to less than 24 hours - show 24-hour clock time
    if (diff < 86400000) {
        return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    }

    // More than 24 hours - show date
    return date.toLocaleDateString();
}

function escapeHtml(text) {
    const div = document.createElement('div');
    div.textContent = text;
    return div.innerHTML;
}

// Truncate text for previews
function truncateText(text, max) {
    if (!text) return '';
    if (text.length <= max) return text;
    return text.slice(0, max - 1) + '…';
}

// Settings management
async function openSettings() {
    app.elements.settingsModal.classList.add('active');
    app.elements.settingsBody.innerHTML = '<div class="settings-loading">Loading configuration...</div>';
    app.elements.settingsSaveBtn.disabled = true;

    try {
        const cfg = await apiCall('/config');
        renderSettingsForm(cfg);
        app.elements.settingsSaveBtn.disabled = false;
        // Check for updates silently
        checkForUpdateSilent();
        // Update theme display in settings
        const currentTheme = document.documentElement.getAttribute('data-theme') || 'light';
        updateThemeIcon(currentTheme);
    } catch (e) {
        app.elements.settingsBody.innerHTML = '<div class="settings-error">Failed to load configuration</div>';
    }
    
    // Add event listener for theme select in settings form
    const themeSelect = document.getElementById('cfg-theme');
    if (themeSelect) {
        themeSelect.addEventListener('change', (e) => {
            const newTheme = e.target.value;
            document.documentElement.setAttribute('data-theme', newTheme);
            // Theme stored in DOM attribute only (no persistence)
            updateThemeIcon(newTheme);
        });
    }
}

function checkForUpdateSilent() {
    // Check for updates in the background, but don't show notifications
    fetch(`${app.config.apiUrl}/update/check`, { method: 'GET' })
        .then(resp => resp.json())
        .then(data => {
            if (data.available === "true") {
                // Highlight the check for updates button in the sidebar
                app.elements.settingsUpdateBtn.classList.add('btn-update-available');
            }
        })
        .catch(() => {});
}

function closeSettings() {
    app.elements.settingsModal.classList.remove('active');
}

function renderSettingsForm(cfg) {
    const nickname = app.state.nickname || '';
    const currentTheme = document.documentElement.getAttribute('data-theme') || 'light';
    app.elements.settingsBody.innerHTML = SETTINGS_FORM_TEMPLATE(cfg, nickname, currentTheme);
}

async function saveSettings() {
    const cfg = {
        node: {
            callsign: document.getElementById('cfg-callsign').value.trim(),
            ssid: parseInt(document.getElementById('cfg-ssid').value) || 0
        },
        network: {
            kiss_host: document.getElementById('cfg-dw-host').value.trim(),
            kiss_port: parseInt(document.getElementById('cfg-dw-port').value) || 8001
        },
        sync: {
            sync_interval: parseInt(document.getElementById('cfg-sync-interval').value) || 60,
            sync_interval_max: parseInt(document.getElementById('cfg-sync-interval-max').value) || 600
        },
        storage: {
            database_path: document.getElementById('cfg-db-path').value.trim() || './rfmpd/messages.db'
        },
        protocol: {
            fragment_threshold: parseInt(document.getElementById('cfg-fragment-threshold').value) || 200,
            payload_encoding: document.getElementById('cfg-encoding').value
        },
        timing: {
            base_delay: parseFloat(document.getElementById('cfg-base-delay').value) || 0.2,
            jitter: parseFloat(document.getElementById('cfg-jitter').value) || 0.4
        },
        logging: {
            level: document.getElementById('cfg-log-level').value,
            file: document.getElementById('cfg-log-file').value.trim() || '',
            max_size: (parseInt(document.getElementById('cfg-log-max-size').value) || 10) * 1048576,
            backup_count: parseInt(document.getElementById('cfg-log-backup-count').value) || 5
        },
        protocol: {
            payload_encoding: document.getElementById('cfg-encoding').value
        }
    };
    
    // Add theme to config
    const themeField = document.getElementById('cfg-theme');
    if (themeField) {
        cfg.protocol = cfg.protocol || {};
        cfg.protocol.theme = themeField.value;
    }
    
    // Nickname stored in app.state only (no persistence)
    const nicknameField = document.getElementById('cfg-nickname');
    if (nicknameField) {
        const nicknameValue = nicknameField.value.trim();
        if (nicknameValue) {
            app.state.nickname = nicknameValue;
        } else {
            app.state.nickname = '';
        }
    }

    app.elements.settingsSaveBtn.disabled = true;
    app.elements.settingsSaveBtn.textContent = 'Saving...';

    try {
        const resp = await fetch(`${app.config.apiUrl}/config`, {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(cfg)
        });
        if (!resp.ok) {
            const err = await resp.json().catch(() => ({ detail: 'unknown error' }));
            throw new Error(err.detail || `HTTP ${resp.status}`);
        }
        showToast('Configuration saved.');
        closeSettings();
    } catch (e) {
        showToast('Failed to save configuration: ' + e.message);
    } finally {
        app.elements.settingsSaveBtn.disabled = false;
        app.elements.settingsSaveBtn.textContent = 'Save';
    }
}

async function checkForUpdate() {
    const btn = app.elements.settingsUpdateBtn;
    if (!btn) return;
    
    btn.disabled = true;
    btn.textContent = 'Checking...';
    
    try {
        const resp = await fetch(`${app.config.apiUrl}/update/check`, { method: 'GET' });
        if (!resp.ok) {
            throw new Error(`HTTP ${resp.status}`);
        }
        const data = await resp.json();
        
        if (data.available === "true") {
            if (confirm(`Update available: ${data.latest_version}\n\n${data.notes || ''}\n\nDownload and install now?`)) {
                await installUpdate();
            } else {
                btn.disabled = false;
                btn.textContent = 'Check for Updates';
                btn.classList.add('btn-update-available');
            }
        } else {
            showToast(`You're on the latest version (${data.latest_version})`);
            btn.disabled = false;
            btn.textContent = 'Check for Updates';
        }
    } catch (e) {
        showToast('Failed to check for updates: ' + e.message);
        btn.disabled = false;
        btn.textContent = 'Check for Updates';
    }
}

async function installUpdate() {
    const btn = app.elements.settingsUpdateBtn;
    if (!btn) return;
    
    btn.textContent = 'Installing...';
    
    try {
        const resp = await fetch(`${app.config.apiUrl}/update/install`, { method: 'POST' });
        if (!resp.ok) {
            const err = await resp.json().catch(() => ({ detail: 'unknown error' }));
            throw new Error(err.detail || `HTTP ${resp.status}`);
        }
        const data = await resp.json();
        
        showToast(data.message || 'Update installed. Please restart the service.');
        btn.disabled = false;
        btn.textContent = 'Check for Updates';
    } catch (e) {
        showToast('Failed to install update: ' + e.message);
        btn.disabled = false;
        btn.textContent = 'Check for Updates';
    }
}


// Add missing styles for no-messages
const style = document.createElement('style');
style.textContent = `
    .no-messages {
        text-align: center;
        padding: var(--spacing-xl);
        color: var(--text-tertiary);
    }
    .no-messages p {
        margin: var(--spacing-sm) 0;
    }
    .channel-badge {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        min-width: 20px;
        height: 20px;
        background: var(--accent, #ff3b30);
        color: white;
        border-radius: 10px;
        padding: 0 6px;
        font-size: 11px;
        font-weight: 600;
        flex-shrink: 0;
    }
`;
document.head.appendChild(style);