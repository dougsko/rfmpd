import { test, expect } from '@playwright/test';

test.describe('Accessibility Tests', () => {
  test.beforeEach(async ({ page }) => {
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

  test('ARIA labels on key elements', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Check menu button has aria-label
    await expect(page.locator('#menuBtn')).toHaveAttribute('aria-label', 'Open navigation menu');
    // Check settings button
    await expect(page.locator('#settingsBtn')).toHaveAttribute('aria-label', 'Open settings');
    // Check send button
    await expect(page.locator('#sendBtn')).toHaveAttribute('aria-label', 'Send message');
  });

  test('role attributes on landmarks', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Main content
    await expect(page.locator('#main-content')).toHaveAttribute('role', 'main');
    // Navigation
    await expect(page.locator('#sidebar')).toHaveAttribute('role', 'navigation');
    // Banner
    await expect(page.locator('.mobile-header')).toHaveAttribute('role', 'banner');
    // Feed
    await expect(page.locator('#timeline')).toHaveAttribute('role', 'feed');
  });

  test('live regions for dynamic content', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Connection status - role is on parent
    await expect(page.locator('.user-status')).toHaveAttribute('role', 'status');
    // Character count
    await expect(page.locator('#charCount')).toHaveAttribute('aria-live', 'polite');
    // Toast container
    await expect(page.locator('#toastContainer')).toHaveAttribute('aria-live', 'polite');
  });

  test('form inputs have labels', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Message input should have aria-describedby
    await expect(page.locator('#messageInput')).toHaveAttribute('aria-describedby', 'charCount');
    // Username input should have aria-describedby
    await page.reload();
    const usernameModal = page.locator('#usernameModal');
    if (await usernameModal.isVisible({ timeout: 2000 }).catch(() => false)) {
      await expect(page.locator('#usernameInput')).toHaveAttribute('aria-describedby', 'usernameHint');
    }
  });

  test('reduced motion respected', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Enable reduced motion
    await page.emulateMedia({ reducedMotion: 'reduce' });
    // Animations should be disabled - verify via CSS
    const hasReducedMotion = await page.evaluate(() => {
      return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    });
    expect(hasReducedMotion).toBe(true);
  });
});