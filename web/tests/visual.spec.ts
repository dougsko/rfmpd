import { test, expect } from '@playwright/test';

test.describe('Visual Regression Tests', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/');
    // Wait for the username modal to appear
    await page.waitForSelector('#usernameModal', { state: 'visible', timeout: 10000 });
    // Enter username and start
    await page.fill('#usernameInput', 'TESTUSER');
    await page.click('#startBtn');
    // Wait for main app to show
    await page.waitForSelector('#app:not(.hidden)', { timeout: 10000 });
    // Wait for any animations
    await page.waitForTimeout(500);
  });

  test('homepage - desktop', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    await expect(page).toHaveScreenshot('homepage-desktop.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('homepage - mobile', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await expect(page).toHaveScreenshot('homepage-mobile.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('username modal', async ({ page }) => {
    // Reload to get back to username modal
    await page.reload();
    await page.waitForSelector('#usernameModal', { state: 'visible', timeout: 10000 });
    await page.setViewportSize({ width: 1280, height: 720 });
    await expect(page).toHaveScreenshot('username-modal.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('sidebar open - desktop', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Sidebar should be open by default on desktop
    await expect(page.locator('.sidebar')).toBeVisible();
    await expect(page).toHaveScreenshot('sidebar-desktop.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('sidebar drawer - mobile', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    // Open sidebar via hamburger menu
    await page.click('#menuBtn');
    await page.waitForTimeout(300); // Wait for animation
    await expect(page.locator('.sidebar')).toHaveClass(/open/);
    await expect(page).toHaveScreenshot('sidebar-mobile.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('settings modal', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Open settings modal
    await page.click('#settingsBtn');
    await page.waitForTimeout(300);
    await expect(page.locator('#settingsModal')).toBeVisible();
    await expect(page).toHaveScreenshot('settings-modal.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('dark theme', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Toggle to dark theme
    await page.evaluate(() => {
      document.documentElement.setAttribute('data-theme', 'dark');
    });
    await page.waitForTimeout(300); // Wait for transition
    await expect(page).toHaveScreenshot('dark-theme.png', {
      fullPage: true,
      animations: 'disabled',
    });
  });

  test('compose area', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 720 });
    // Focus on compose area
    await page.fill('#messageInput', 'Test message for visual regression');
    await page.waitForTimeout(100);
    await expect(page.locator('.compose-area')).toHaveScreenshot('compose-area.png', {
      animations: 'disabled',
    });
  });
});