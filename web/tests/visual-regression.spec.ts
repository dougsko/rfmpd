import { test, expect } from './fixtures/mock-api';

// High tolerance for cross-platform rendering differences (fonts, antialiasing, etc.)
const TOLERANCE = 5000;

test.describe('Visual Regression Tests (Mocked)', () => {
  test.beforeEach(async ({ page, mockApi }) => {
    await mockApi.setupRoutes(page);
    await page.goto('/');
    // Handle username modal
    const usernameModal = page.locator('#usernameModal');
    if (await usernameModal.isVisible({ timeout: 2000 }).catch(() => false)) {
      await page.fill('#usernameInput', 'TESTUSER');
      await page.click('#startBtn');
      await page.waitForSelector('#app:not(.hidden)', { timeout: 10000 });
    } else {
      await page.waitForSelector('#app:not(.hidden)', { timeout: 10000 });
    }
  });

  test('initial empty timeline', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#timeline', { state: 'visible' });
    
    // Wait for initial render
    await page.waitForTimeout(500);
    
    // Take screenshot of empty timeline
    await expect(page.locator('#timeline')).toHaveScreenshot('empty-timeline.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('timeline with existing messages', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#timeline', { state: 'visible' });
    
    // Wait for messages to actually load and render (mock API returns 2 messages)
    await page.waitForSelector('.message', { state: 'visible', timeout: 10000 });
    await page.waitForTimeout(500);
    
    // Take screenshot of the main content area which contains the full timeline with messages
    // The timeline element itself has flex:1 sizing but messages overflow - capture main-content instead
    await expect(page.locator('.main-content')).toHaveScreenshot('timeline-with-messages.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('compose area', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('.compose-area', { state: 'visible' });
    
    await expect(page.locator('.compose-area')).toHaveScreenshot('compose-area.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('sidebar channels list', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#channelsList', { state: 'visible' });
    
    await expect(page.locator('#channelsList')).toHaveScreenshot('channels-list.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('message posting flow with screenshot', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#timeline', { state: 'visible' });

    // Type a message (fixed for consistent character count)
    const testMessage = 'Visual test message for screenshot';
    await page.fill('#messageInput', testMessage);
    
    // Wait for character count to update and textarea to resize
    await page.waitForTimeout(500);
    
    // Screenshot before sending
    await expect(page.locator('.compose-box')).toHaveScreenshot('compose-before-send.png', {
      maxDiffPixels: TOLERANCE,
    });

    // Click send
    await page.click('#sendBtn');

    // Wait for OUR specific message to appear at the top
    await expect(page.locator(`.message:has-text("${testMessage}")`).first()).toBeVisible({ timeout: 10000 });

    // Wait for animation
    await page.waitForTimeout(500);

    // Screenshot after message appears in timeline
    await expect(page.locator('#timeline')).toHaveScreenshot('timeline-after-post.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('reply flow with screenshot', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#timeline', { state: 'visible' });

    // Post a message first
    const timestamp = Date.now();
    const originalMessage = `Original message ${timestamp}`;
    await page.fill('#messageInput', originalMessage);
    await page.click('#sendBtn');
    await expect(page.locator('.message').first()).toContainText(originalMessage, { timeout: 5000 });

    // Get message ID and author
    const messageId = await page.locator('.message').first().getAttribute('data-message-id');
    const author = await page.locator('.message .message-author').first().textContent();

    // Trigger reply via exposed function
    await page.evaluate(([msgId, auth]) => {
      // @ts-ignore
      window.replyToMessage(msgId, auth);
    }, [messageId, author]);

    // Wait for reply-to indicator
    await expect(page.locator('#replyToBox')).toBeVisible({ timeout: 5000 });

    // Screenshot of reply state
    await expect(page.locator('.compose-area')).toHaveScreenshot('compose-reply-mode.png', {
      maxDiffPixels: TOLERANCE,
    });

    // Type reply
    const replyMessage = `Reply ${timestamp}`;
    await page.fill('#messageInput', replyMessage);
    await page.click('#sendBtn');

    // Wait for reply
    await expect(page.locator(`.message:has-text("${replyMessage}")`).first()).toBeVisible({ timeout: 10000 });
    await page.waitForTimeout(500);

    // Screenshot of timeline with reply
    await expect(page.locator('#timeline')).toHaveScreenshot('timeline-with-reply.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('mobile view - timeline', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await page.waitForSelector('#timeline', { state: 'visible' });
    await page.waitForTimeout(500);
    
    await expect(page.locator('#timeline')).toHaveScreenshot('mobile-timeline.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('mobile view - compose', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await page.waitForSelector('.compose-area', { state: 'visible' });
    
    await expect(page.locator('.compose-area')).toHaveScreenshot('mobile-compose.png', {
      maxDiffPixels: TOLERANCE,
    });
  });

  test('dark mode', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForSelector('#timeline', { state: 'visible' });
    
    // Toggle theme to dark
    await page.click('#settingsBtn');
    await page.waitForSelector('#settingsModal.active', { timeout: 5000 });
    await page.click('#settingsThemeBtn');
    await page.waitForTimeout(300);
    
    // Close settings
    await page.click('#closeSettingsBtn');
    // Wait for modal to be hidden (no .active class, not visible)
    await page.waitForFunction(() => {
      const modal = document.getElementById('settingsModal');
      return !modal.classList.contains('active');
    }, { timeout: 5000 });
    await page.waitForTimeout(300);
    
    // Screenshot in dark mode
    await expect(page.locator('#app')).toHaveScreenshot('dark-mode.png', {
      maxDiffPixels: TOLERANCE,
    });
  });
});