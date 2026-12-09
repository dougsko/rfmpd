import { test as base, Page, Route } from '@playwright/test';

// Mock message data
const mockMessages = [
  {
    id: 'msg-1',
    author: 'alpha',
    body: 'Hello from alpha!',
    channel: 'general',
    from_node: 'K3DEP-1',
    timestamp: '20261209T003712.018Z',
    seq: 1,
  },
  {
    id: 'msg-2',
    author: 'beta',
    body: 'Test message from beta',
    channel: 'general',
    from_node: 'K3DEP-2',
    timestamp: '20261209T003600.000Z',
    seq: 2,
  },
];

const mockChannels = [
  {
    name: 'general',
    message_count: 2,
    unique_nodes: 2,
    first_message: '2026-12-08T19:36:00-05:00',
    last_message: '2026-12-08T19:37:12-05:00',
  },
  {
    name: 'emergency',
    message_count: 0,
    unique_nodes: 0,
    first_message: null,
    last_message: null,
  },
];

const mockStatus = {
  callsign: 'N0CALL',
  ssid: 0,
  connected_to_kiss: true,
  uptime_seconds: 3600,
  total_messages: 2,
  active_nodes: 2,
  channels: ['general', 'emergency'],
  kiss_host: '127.0.0.1',
  kiss_port: 8001,
};

const mockNodes = [
  { callsign: 'K3DEP-1', last_heard: '2026-12-08T19:37:12-05:00', messages: 1 },
  { callsign: 'K3DEP-2', last_heard: '2026-12-08T19:36:00-05:00', messages: 1 },
];

const mockConfig = {
  node: { callsign: 'N0CALL', ssid: 0 },
  network: { kiss_host: '127.0.0.1', kiss_port: 8001, reconnect_interval: 5, offline_mode: true },
  protocol: { fragment_threshold: 200, payload_encoding: 'none' },
  timing: { base_delay: 0.2, jitter: 0.4 },
  sync: { sync_interval: 60, sync_interval_max: 120, full_sync_interval: 60 },
  storage: { database_path: './rfmpd/messages.db' },
  api: { host: '0.0.0.0', port: 8080, cors_origins: ['*'] },
  logging: { level: 'INFO', file: './rfmpd/rfmpd.log', max_size: 10485760, backup_count: 5 },
};

let messageIdCounter = 3;
let postedMessages: any[] = [];

// Reset mock state before each test
function resetMockState() {
  messageIdCounter = 3;
  postedMessages = [...mockMessages];
}

function generateMessageId(): string {
  return `msg-${messageIdCounter++}`;
}

export const test = base.extend<{
  mockApi: {
    setupRoutes: (page: Page) => Promise<void>;
    reset: () => void;
    getPostedMessages: () => any[];
  };
}>({
  mockApi: async ({ page }, use) => {
    const api = {
      setupRoutes: async (page: Page) => {
        resetMockState();

        // Mock GET /messages
        await page.route('**/messages*', async (route: Route) => {
          const url = new URL(route.request().url());
          const channel = url.searchParams.get('channel') || 'general';
          const limit = parseInt(url.searchParams.get('limit') || '50');
          const before = url.searchParams.get('before');

          let filtered = postedMessages.filter(m => m.channel === channel);

          if (before) {
            // Simple timestamp filtering for pagination
            const [beforeTs] = before.split(':');
            filtered = filtered.filter(m => m.timestamp < beforeTs);
          }

          filtered = filtered.slice(0, limit);

          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(filtered),
          });
        });

        // Mock POST /messages
        await page.route('**/messages', async (route: Route) => {
          if (route.request().method() === 'POST') {
            const postData = route.request().postData();
            const body = JSON.parse(postData || '{}');

            const newMessage = {
              id: generateMessageId(),
              author: body.author || 'TESTUSER',
              body: body.body || '',
              channel: body.channel || 'general',
              from_node: 'N0CALL-0',
              timestamp: new Date().toISOString().replace(/[-:]/g, '').replace(/\..+/, ''),
              seq: postedMessages.length + 1,
              reply_to: body.reply_to || null,
            };

            // Prepend to simulate new messages at top
            postedMessages.unshift(newMessage);

            await route.fulfill({
              status: 201,
              contentType: 'application/json',
              body: JSON.stringify(newMessage),
            });
          } else {
            await route.continue();
          }
        });

        // Mock GET /messages/:id
        await page.route('**/messages/**', async (route: Route) => {
          const url = new URL(route.request().url());
          const parts = url.pathname.split('/');
          const id = parts[parts.length - 1];

          const message = postedMessages.find(m => m.id === id);
          if (message) {
            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify(message),
            });
          } else {
            await route.fulfill({ status: 404, body: 'Not found' });
          }
        });

        // Mock GET /channels
        await page.route('**/channels*', async (route: Route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(mockChannels),
          });
        });

        // Mock POST /channels
        await page.route('**/channels', async (route: Route) => {
          if (route.request().method() === 'POST') {
            const postData = route.request().postData();
            const body = JSON.parse(postData || '{}');
            
            const newChannel = {
              name: body.name,
              message_count: 0,
              unique_nodes: 0,
              first_message: null,
              last_message: null,
            };
            mockChannels.push(newChannel);

            await route.fulfill({
              status: 201,
              contentType: 'application/json',
              body: JSON.stringify(newChannel),
            });
          } else {
            await route.continue();
          }
        });

        // Mock DELETE /channels/:name
        await page.route('**/channels/**', async (route: Route) => {
          if (route.request().method() === 'DELETE') {
            const url = new URL(route.request().url());
            const parts = url.pathname.split('/');
            const name = parts[parts.length - 1];
            
            const idx = mockChannels.findIndex(c => c.name === name);
            if (idx !== -1) {
              mockChannels.splice(idx, 1);
              await route.fulfill({ status: 204 });
            } else {
              await route.fulfill({ status: 404, body: 'Not found' });
            }
          } else {
            await route.continue();
          }
        });

        // Mock GET /status
        await page.route('**/status', async (route: Route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(mockStatus),
          });
        });

        // Mock GET /nodes
        await page.route('**/api/nodes', async (route: Route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(mockNodes),
          });
        });

        // Mock GET /config
        await page.route('**/api/config*', async (route: Route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(mockConfig),
          });
        });

        // Mock POST /config/callsign
        await page.route('**/config/callsign', async (route: Route) => {
          if (route.request().method() === 'POST') {
            const postData = route.request().postData();
            const body = JSON.parse(postData || '{}');
            mockConfig.node.callsign = body.callsign;
            if (body.ssid !== undefined) mockConfig.node.ssid = body.ssid;

            await route.fulfill({
              status: 200,
              contentType: 'application/json',
              body: JSON.stringify({ success: true, callsign: body.callsign }),
            });
          } else {
            await route.continue();
          }
        });

        // Mock GET /version
        await page.route('**/version', async (route: Route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ version: 'test', build: 'test' }),
          });
        });

        // Mock WebSocket - we'll handle this by mocking the connection
        await page.route('**/stream', async (route: Route) => {
          await route.fulfill({
            status: 101,
            headers: { 'Upgrade': 'websocket', 'Connection': 'Upgrade' },
            body: '',
          });
        });

        // Mock favicon
        await page.route('**/favicon.ico', async (route: Route) => {
          await route.fulfill({ status: 204 });
        });
      },

      reset: () => {
        resetMockState();
      },

      getPostedMessages: () => postedMessages,
    };

    await use(api);
  },
});

export { expect } from '@playwright/test';