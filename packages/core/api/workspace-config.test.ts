// @vitest-environment node

import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

describe("workspace configuration", () => {
  const client = new ApiClient("https://api.test");
  const file = new File(["zip"], "snapshot.zip");
  const target = {
    id: "ws", slug: "demo", name: "Demo",
    omit_secrets: true,
    changes: [{ name: "Review", kind: "squad", action: "create" }],
  };
  const preview = {
    workspace_id: "ws",
    targets: [target],
    review: "preview",
    applied: false,
  };

  it("downloads a ZIP without opting in to secrets or TeamBridge", async () => {
    const fetch = vi.fn().mockResolvedValue(new Response("zip"));
    vi.stubGlobal("fetch", fetch);
    const blob = await client.exportWorkspaceConfig("ws", { allWorkspaces: true, secrets: false, teambridge: false });
    expect(await blob.text()).toBe("zip");
    expect(fetch).toHaveBeenCalledWith(
      "https://api.test/api/workspaces/ws/configuration/export?scope=all&secrets=omit&teambridge=false",
      expect.objectContaining({ method: "POST" }),
    );
  });

  it("resubmits the selected file with the exact review only on apply", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(preview))
      .mockResolvedValueOnce(Response.json({ ...preview, applied: true }));
    vi.stubGlobal("fetch", fetch);
    const result = await client.importWorkspaceConfig("ws", file);
    expect(result.targets[0]?.changes[0]?.fields).toEqual([]);
    await client.importWorkspaceConfig("ws", file, result.review);
    const [plan, apply] = fetch.mock.calls;
    expect(plan?.[0]).toMatch(/\/plan$/);
    expect(plan?.[1].body.has("review")).toBe(false);
    expect(apply?.[0]).toMatch(/\/apply$/);
    expect(apply?.[1].body.get("review")).toBe(preview.review);
    expect(apply?.[1].body.get("file").name).toBe(file.name);
  });

  it.each([
    { ...preview, workspace_id: "other" },
    { ...preview, review: null },
    { ...preview, applied: true },
    { ...preview, targets: [] },
    { ...preview, targets: [{ ...target, changes: [{ ...target.changes[0], action: "future" }] }] },
  ])("rejects a malformed or mismatched preview", async (raw) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(raw)));
    await expect(client.importWorkspaceConfig("ws", file)).rejects.toThrow("verify");
  });
});
