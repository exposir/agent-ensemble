import { openExternalUrl } from "@getpaseo/plugin/client";

export async function openExternal(url: string): Promise<void> {
  await openExternalUrl(url);
}
