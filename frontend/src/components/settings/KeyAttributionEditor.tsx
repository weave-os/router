import { useState } from "react";

import { Input } from "@/components/Input";
import { api, type APIKey, type APIKeyAttributionKind } from "@/lib/api";
import { Button } from "@/shared/components/molecules/Button";
import { Appearance } from "@/shared/components/types";

export function KeyAttributionEditor({
  apiKey,
  onSaved,
  onError,
}: {
  apiKey: APIKey;
  onSaved: (key: APIKey) => void;
  onError: (error: string | null) => void;
}) {
  const savedKind = apiKey.attribution_kind ?? "person";
  const savedLabel = apiKey.attribution_label ?? "";
  const [kind, setKind] = useState<APIKeyAttributionKind>(savedKind);
  const [label, setLabel] = useState(savedLabel);
  const [saving, setSaving] = useState(false);
  const nextLabel = kind === "person" ? "" : label.trim();
  const valid = kind === "person" || (nextLabel !== "" && [...nextLabel].length <= 64);

  async function save(event: React.FormEvent) {
    event.preventDefault();
    if (!valid || saving) return;
    onError(null);
    setSaving(true);
    try {
      onSaved(await api.keys.setAttribution(apiKey.id, kind, nextLabel));
    } catch (error: unknown) {
      onError(error instanceof Error ? error.message : "Failed to update key attribution.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <details className="mt-2 text-xs text-muted-foreground">
      <summary className="cursor-pointer">
        Attribution: {savedKind}
        {savedLabel && <> · {savedLabel}</>}
      </summary>
      <form onSubmit={save} className="mt-2 flex flex-wrap items-end gap-2">
        <label className="flex flex-col gap-1">
          Attribution kind
          <select
            className="rounded border border-border bg-background px-2 py-1"
            value={kind}
            disabled={saving}
            onChange={event => setKind(event.target.value as APIKeyAttributionKind)}
          >
            <option value="person">Person</option>
            <option value="pipeline">Pipeline</option>
            <option value="project">Project</option>
          </select>
        </label>
        {kind !== "person" && (
          <Input
            id={"attribution-label-" + apiKey.id}
            label="Attribution label (1–64 characters)"
            value={label}
            disabled={saving}
            required
            onChange={event => setLabel(event.target.value)}
          />
        )}
        <Button
          type="submit"
          size="sm"
          appearance={Appearance.Hollow}
          disabled={saving || !valid || (kind === savedKind && nextLabel === savedLabel)}
        >
          {saving ? "Saving…" : "Save attribution"}
        </Button>
        <p className="w-full">Changes also apply to past spend in reports.</p>
      </form>
    </details>
  );
}
