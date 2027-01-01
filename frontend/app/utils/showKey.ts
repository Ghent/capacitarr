/** The ID of a season's show in its app. A season's ID is "<show ID>-s<number>". */
export function showIdOf(externalId: string): string | undefined {
  return externalId.match(/^(.+)-s\d+$/)?.[1];
}

/** Identifies a show or the show of a season. Titles are not unique. */
export function showKeyOf(item: { integrationId: number; externalId: string }): string {
  return `${item.integrationId}:${showIdOf(item.externalId) ?? item.externalId}`;
}
