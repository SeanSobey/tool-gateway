import { render, screen } from '@testing-library/react';
import { setupUser } from '../test/user';
import { describe, expect, it } from 'vitest';
import { ThemeToggle } from '../components/ThemeToggle';
import { media } from '../test/setup';
import { THEME_STORAGE_KEY, ThemeProvider, useTheme } from './theme';

function Probe() {
  const { resolved } = useTheme();
  return <output data-testid="resolved">{resolved}</output>;
}

const ui = () => (
  <ThemeProvider>
    <ThemeToggle />
    <Probe />
  </ThemeProvider>
);

describe('theme toggle', () => {
  it('follows the system setting by default', () => {
    media.dark = true;
    render(ui());
    expect(screen.getByTestId('resolved').textContent).toBe('dark');
    expect(document.documentElement.hasAttribute('data-theme')).toBe(false);
    expect(screen.getByRole('button', { name: /Theme: System \(dark\)/ })).toBeTruthy();
  });

  it('cycles system, light, dark, system and remembers the choice', async () => {
    const user = setupUser();
    render(ui());
    const btn = screen.getByRole('button', { name: /Theme:/ });

    await user.click(btn);
    expect(document.documentElement.getAttribute('data-theme')).toBe('light');
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('light');

    await user.click(btn);
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark');
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark');
    expect(screen.getByTestId('resolved').textContent).toBe('dark');

    await user.click(btn);
    expect(document.documentElement.hasAttribute('data-theme')).toBe(false);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
  });

  it('restores a remembered choice on the next load', () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'dark');
    render(ui());
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark');
    expect(screen.getByRole('button', { name: /Theme: Dark/ })).toBeTruthy();
  });
});
