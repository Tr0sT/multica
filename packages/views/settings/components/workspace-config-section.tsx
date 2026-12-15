"use client";

import { useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import type { Workspace } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import { Download, Upload } from "@multica/ui/icons";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { downloadBlob } from "../../editor/utils/mermaid-export";
import { useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection } from "./settings-layout";

type Preview = {
  file: File;
  plan: Awaited<ReturnType<typeof api.importWorkspaceConfig>>;
};

export function WorkspaceConfigSection({ workspace }: { workspace: Workspace }) {
  const { t } = useT("settings");
  const qc = useQueryClient();
  const picker = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [allWorkspaces, setAllWorkspaces] = useState(true);
  const [secrets, setSecrets] = useState(false);
  const [teambridge, setTeambridge] = useState(false);
  const [preview, setPreview] = useState<Preview | null>(null);
  const targets = preview?.plan.targets.map((ws) => ({
    ...ws,
    changes: ws.changes.filter((change) => change.action !== "noop"),
  })) ?? [];
  const total = targets.reduce((sum, ws) => sum + ws.changes.length, 0);
  const mixedSecrets = targets.some((ws) => ws.omit_secrets !== targets[0]?.omit_secrets);
  const target = { name: workspace.name, slug: workspace.slug };

  const showError = (err: unknown) =>
    toast.error(err instanceof Error ? err.message : t(($) => $.configuration.failed));

  async function inspect(file: File) {
    setBusy(true);
    try {
      const plan = await api.importWorkspaceConfig(workspace.id, file);
      setPreview({ file, plan });
      setOpen(true);
    } catch (err) {
      showError(err);
    } finally {
      setBusy(false);
    }
  }

  async function confirm() {
    setBusy(true);
    try {
      if (preview) {
        await api.importWorkspaceConfig(workspace.id, preview.file, preview.plan.review);
        toast.success(t(($) => $.configuration.applied, { total, workspaces: targets.length }));
      } else {
        const blob = await api.exportWorkspaceConfig(workspace.id, { allWorkspaces, secrets, teambridge });
        const base = allWorkspaces ? "multica" : workspace.slug;
        downloadBlob(blob, `${base}${secrets ? "-private" : ""}.zip`);
      }
    } catch (err) {
      showError(err);
    } finally {
      // Apply may have completed some resources even if a later operation failed.
      if (preview) {
        const changed = targets.filter((ws) => ws.changes.length > 0);
        void qc.invalidateQueries({ predicate: (q) => changed.some((ws) => q.queryKey.includes(ws.id)) });
      }
      setBusy(false);
      setOpen(false);
    }
  }

  return (
    <SettingsSection anchor="configuration" title={t(($) => $.configuration.title)}>
      <SettingsCard>
        <SettingsRow
          label="multica-declarative"
          description={t(($) => $.configuration.description)}
          size="none"
        >
          <div className="flex flex-wrap gap-2 sm:justify-end">
            <Button variant="outline" size="sm" disabled={busy} onClick={() => {
              setPreview(null);
              setAllWorkspaces(true);
              setSecrets(false);
              setTeambridge(false);
              setOpen(true);
            }}>
              <Download /> {t(($) => $.configuration.export)}
            </Button>
            <Button variant="outline" size="sm" disabled={busy} onClick={() => picker.current?.click()}>
              <Upload /> {busy && !open ? t(($) => $.configuration.checking) : t(($) => $.configuration.import)}
            </Button>
            <input
              ref={picker}
              hidden
              type="file"
              accept=".zip,application/zip"
              aria-label={t(($) => $.configuration.import)}
              onChange={(event) => {
                const file = event.target.files?.[0];
                event.target.value = "";
                if (file) void inspect(file);
              }}
            />
          </div>
        </SettingsRow>
      </SettingsCard>
      <Dialog
        open={open}
        onOpenChange={(value) => { if (!busy) setOpen(value); }}
        onOpenChangeComplete={(value) => { if (!value) setPreview(null); }}
      >
        <DialogContent showCloseButton={!busy} className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {preview ? t(($) => $.configuration.review) : t(($) => $.configuration.export)}
            </DialogTitle>
            <DialogDescription className="break-words">
              {preview
                ? preview.file.name
                : allWorkspaces
                  ? t(($) => $.configuration.all_hint)
                  : t(($) => $.configuration.source, target)}
            </DialogDescription>
          </DialogHeader>
          {preview ? (
            <div className="space-y-3">
              <div className="max-h-[50vh] space-y-4 overflow-y-auto">
                {targets.map((ws) => (
                  <section key={ws.id} className="space-y-2">
                    <h3 className="break-words text-body font-medium">
                      {t(($) => $.configuration.target, { name: ws.name, slug: ws.slug })}
                    </h3>
                    {ws.changes.length === 0 ? (
                      <p className="text-caption text-muted-foreground">{t(($) => $.configuration.unchanged)}</p>
                    ) : (
                      <>
                        {mixedSecrets && (
                          <p className="text-caption text-muted-foreground">
                            {ws.omit_secrets
                              ? t(($) => $.configuration.preserve)
                              : t(($) => $.configuration.replace)}
                          </p>
                        )}
                        <ul className="divide-y divide-surface-border rounded-lg border border-surface-border">
                          {ws.changes.map(({ action, kind, name, fields }) => (
                            <li key={`${kind}:${name}`} className="flex items-start justify-between gap-3 px-3 py-2">
                              <div className="min-w-0 break-words">
                                <p className="text-body font-medium">{name}</p>
                                <p className="text-caption text-muted-foreground">
                                  {[kind, ...fields].join(" · ")}
                                </p>
                              </div>
                              <span className="shrink-0 text-label">
                                {action === "create"
                                  ? t(($) => $.configuration.create)
                                  : t(($) => $.configuration.update)}
                              </span>
                            </li>
                          ))}
                        </ul>
                      </>
                    )}
                  </section>
                ))}
              </div>
              {total > 0 && (
                <p className="text-caption text-muted-foreground">
                  {!mixedSecrets && (targets[0]?.omit_secrets
                    ? t(($) => $.configuration.preserve)
                    : t(($) => $.configuration.replace))}
                  {" "}{t(($) => $.configuration.sync)}
                </p>
              )}
            </div>
          ) : (
            <div className="space-y-4">
              <label className="flex items-center justify-between gap-3 text-body">
                {t(($) => $.configuration.all)}
                <Switch checked={allWorkspaces} onCheckedChange={setAllWorkspaces} disabled={busy} />
              </label>
              <label className="flex items-center justify-between gap-3 text-body">
                {t(($) => $.configuration.teambridge)}
                <Switch checked={teambridge} onCheckedChange={setTeambridge} disabled={busy} />
              </label>
              <label className="flex items-center justify-between gap-3 text-body">
                {t(($) => $.configuration.secrets)}
                <Switch checked={secrets} onCheckedChange={setSecrets} disabled={busy} />
              </label>
              <p className="text-caption text-muted-foreground">
                {secrets ? t(($) => $.configuration.private) : t(($) => $.configuration.omitted)}
              </p>
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" disabled={busy} onClick={() => setOpen(false)}>
              {preview && !total ? t(($) => $.configuration.close) : t(($) => $.workspace.confirm_cancel)}
            </Button>
            {(!preview || total > 0) && (
              <Button disabled={busy} aria-busy={busy} onClick={() => void confirm()}>
                {preview
                  ? t(($) => $.configuration.apply, { total, workspaces: targets.length })
                  : t(($) => $.configuration.download)}
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingsSection>
  );
}
