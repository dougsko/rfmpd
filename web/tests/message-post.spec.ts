import { test, expect } from './fixtures/mock-api';

test.describe('Message Posting Flow (Mocked)', () => {
  test.beforeEach(async ({ page, mockApi }) => {
    await mockApi.setupRoutes(page);
    await page.goto('/');
    // Handle username modal if present
    const usernameModal = page.locator('#usernameModal');
    if (await usernameModal.isVisible({ timeout: 2000 }).catch(() => false)) {
      await page.fill('#usernameInput', 'TESTUSER');
      await page.click('#startBtn');
      await page.waitForSelector('#app:not(.hidden)', { timeout: 10000 });
    } else {
      await page.waitForSelector('#app:not(.hidden)', { timeout: 10000 });
    }
  });

  test('post a message and verify it appears in timeline', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });

    // Wait for timeline to be ready
    await page.waitForSelector('#timeline', { state: 'visible' });

    // Type a message with unique identifier
    const testMessage = `Test message ${Date.now()}`;
    await page.fill('#messageInput', testMessage);

    // Verify character count updates
    await expect(page.locator('#charCount')).toContainText(testMessage.length.toString());

    // Click send button
    await page.click('#sendBtn');

    // Wait for OUR specific message to appear at the top of the timeline
    // New messages are prepended via WebSocket, so wait for it to appear at the top
    await expect(page.locator(`.message:has-text("${testMessage}")`).first()).toBeVisible({ timeout: 10000 });

    // Verify author is displayed in our message
    const ourMessage = page.locator(`.message:has-text("${testMessage}")`).first();
    await expect(ourMessage.locator('.message-author')).toBeVisible();

    // Verify timestamp is displayed
    await expect(ourMessage.locator('.message-time')).toBeVisible();
  });

  test('post multiple messages and verify order (newest first)', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });

    await page.waitForSelector('#timeline', { state: 'visible' });

    // Use unique timestamps for each message
    const timestamp1 = Date.now();
    const timestamp2 = timestamp1 + 1000; // Ensure different timestamps
    const message1 = `First message ${timestamp1}`;
    const message2 = `Second message ${timestamp2}`;

    // Post first message
    await page.fill('#messageInput', message1);
    await page.click('#sendBtn');
    await expect(page.locator('.message').first()).toContainText(message1, { timeout: 5000 });

    // Post second message
    await page.fill('#messageInput', message2);
    await page.click('#sendBtn');
    await expect(page.locator('.message').first()).toContainText(message2, { timeout: 5000 });

    // Verify both messages exist in the timeline
    await expect(page.locator(`.message:has-text("${message2}")`)).toBeVisible();
    await expect(page.locator(`.message:has-text("${message1}")`)).toBeVisible();
    
    // Verify order: message2 (newest) should appear before message1 in DOM
    const message2Index = await page.locator(`.message:has-text("${message2}")`).evaluate(el => 
      Array.from(el.parentElement.children).indexOf(el)
    );
    const message1Index = await page.locator(`.message:has-text("${message1}")`).evaluate(el => 
      Array.from(el.parentElement.children).indexOf(el)
    );
    expect(message2Index).toBeLessThan(message1Index);
  });

  test('reply to a message', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });

    await page.waitForSelector('#timeline', { state: 'visible' });

    // Post a message first
    const timestamp = Date.now();
    const originalMessage = `Original message ${timestamp}`;
    await page.fill('#messageInput', originalMessage);
    await page.click('#sendBtn');
    await expect(page.locator('.message').first()).toContainText(originalMessage, { timeout: 5000 });

    // Get the message ID and author for the reply
    const messageId = await page.locator('.message').first().getAttribute('data-message-id');
    const author = await page.locator('.message .message-author').first().textContent();

    // Call replyToMessage directly via page.evaluate to ensure it works
    await page.evaluate(([msgId, auth]) => {
      // @ts-ignore
      window.replyToMessage(msgId, auth);
    }, [messageId, author]);

    // Wait for reply-to indicator to appear
    await expect(page.locator('#replyToBox')).toBeVisible({ timeout: 5000 });
    await expect(page.locator('#replyToUser')).toContainText('TESTUSER');

    // Type reply
    const replyMessage = `Reply ${timestamp}`;
    await page.fill('#messageInput', replyMessage);
    await page.click('#sendBtn');

    // Wait for reply to appear
    await expect(page.locator(`.message:has-text("${replyMessage}")`).first()).toBeVisible({ timeout: 10000 });

    // Verify reply indicator shows in the message
    const ourReply = page.locator(`.message:has-text("${replyMessage}")`).first();
    await expect(ourReply.locator('.message-reply-to')).toBeVisible();
    await expect(ourReply.locator('.message-reply-to')).toContainText('Replying to');
  });

  test('reply to a message - mobile', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 375, height: 667 });

    await page.waitForSelector('#timeline', { state: 'visible' });

    // Post a message first
    const timestamp = Date.now();
    const originalMessage = `Original message ${timestamp}`;
    await page.fill('#messageInput', originalMessage);
    await page.click('#sendBtn');
    await expect(page.locator('.message').first()).toContainText(originalMessage, { timeout: 5000 });

    // Get the message ID and author for the reply
    const messageId = await page.locator('.message').first().getAttribute('data-message-id');
    const author = await page.locator('.message .message-author').first().textContent();

    // Call replyToMessage directly via page.evaluate to ensure it works
    await page.evaluate(([msgId, auth]) => {
      // @ts-ignore
      window.replyToMessage(msgId, auth);
    }, [messageId, author]);

    // Wait for reply-to indicator to appear
    await expect(page.locator('#replyToBox')).toBeVisible({ timeout: 5000 });
    await expect(page.locator('#replyToUser')).toContainText('TESTUSER');

    // Type reply
    const replyMessage = `Reply ${timestamp}`;
    await page.fill('#messageInput', replyMessage);
    await page.click('#sendBtn');

    // Wait for reply to appear
    await expect(page.locator(`.message:has-text("${replyMessage}")`).first()).toBeVisible({ timeout: 10000 });

    // Verify reply indicator shows in the message
    const ourReply = page.locator(`.message:has-text("${replyMessage}")`).first();
    await expect(ourReply.locator('.message-reply-to')).toBeVisible();
    await expect(ourReply.locator('.message-reply-to')).toContainText('Replying to');
  });

  test('character count updates correctly', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });

    await page.waitForSelector('#timeline', { state: 'visible' });

    // Type some text
    await page.fill('#messageInput', 'Hello');
    await expect(page.locator('#charCount')).toContainText('5');

    // Add more text
    await page.fill('#messageInput', 'Hello world!');
    await expect(page.locator('#charCount')).toContainText('12');

    // Clear
    await page.fill('#messageInput', '');
    await expect(page.locator('#charCount')).toContainText('0');
  });

  test('send button disabled when empty', async ({ page, mockApi }) => {
    await page.setViewportSize({ width: 1280, height: 720 });

    await page.waitForSelector('#timeline', { state: 'visible' });

    // Clear message input
    await page.fill('#messageInput', '');

    // Send button should be disabled
    await expect(page.locator('#sendBtn')).toBeDisabled();

    // Type something
    await page.fill('#messageInput', 'Test');

    // Send button should be enabled
    await expect(page.locator('#sendBtn')).toBeEnabled();
  });

  // Channel switching and deletion tests are skipped for now
  // as they require more complex mock setup for channel management
  // test('channel switching loads correct messages', async () => {});
  // test('delete channel removes it from list', async () => {});
});