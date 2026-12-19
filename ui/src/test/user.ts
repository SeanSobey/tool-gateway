import userEvent from '@testing-library/user-event';

/**
 * userEvent for screen tests, with no pause between the events it sends.
 *
 * By default userEvent waits a setTimeout(0) after every key and every pointer step. On
 * Windows each of those waits lasts a system timer tick (about 15.6 ms), so typing 26
 * characters cost some 400 ms and each click 30 to 50 ms, before the app did anything.
 * With `delay: null` the same events go out in the same order, through the same handlers:
 * every keydown, keypress, input and keyup, every pointer and mouse event. Testing
 * Library wraps each event in act(), so React renders after every key as it does for a
 * person typing. Nothing in the app waits for time to pass between keys; where a test
 * needs the app's requests to finish, it waits for them with settle() or mark().
 */
export function setupUser() {
  return userEvent.setup({ delay: null });
}

/**
 * Puts free text into a field as a person pasting it: a click on the field, then one
 * paste. The tests use it for longer text (reasons, patterns, host names, command lines,
 * the command palette's query) in fields that react only to their value: none of them has
 * a handler for letter keys (the palette's handles only arrows and Enter), so the value the
 * app sees, and everything it does with it, is what typing gave. Typing renders the whole
 * screen once per character, and for a 60-character command line that was most of a
 * test's time. Keys the app does listen for (Enter, arrows, Home) are still sent as keys,
 * and short values are still typed.
 *
 * Like `user.type`, the click puts the caret at the end of what the field already holds.
 */
export async function fill(user: ReturnType<typeof setupUser>, field: HTMLElement, text: string): Promise<void> {
  await user.click(field);
  await user.paste(text);
}
