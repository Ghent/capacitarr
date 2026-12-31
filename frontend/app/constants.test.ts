// @vitest-environment node
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { ACTIVITY_FEED_EVENT_TYPES, BACKGROUND_EVENT_TYPES } from '~/constants';

/** Every event type that the backend can send, read from its source code. */
function backendEventTypes(): string[] {
  const folder = fileURLToPath(new URL('../../backend/internal/events/', import.meta.url));
  return readdirSync(folder)
    .filter((file) => file.endsWith('.go') && !file.endsWith('_test.go'))
    .flatMap((file) => [
      ...readFileSync(folder + file, 'utf8').matchAll(/EventType\(\) string \{\s*return "(\w+)"/g),
    ])
    .map((match) => match[1]!);
}

describe('event types', () => {
  // A browser only receives the event types that it asks for. A missing one would show up
  // in the activity feed after a reload, but not live.
  it('are either in the live activity feed or background events', () => {
    const known = [...ACTIVITY_FEED_EVENT_TYPES, ...BACKGROUND_EVENT_TYPES];
    expect(known.toSorted()).toEqual(backendEventTypes().toSorted());
  });
});
