"use client";

import { Button } from "@/shared/components/molecules/Button";
import { Appearance } from "@/shared/components/types";
import { copyToClipboard } from "@/shared/tools/clipboard";

import { Check, Copy } from "lucide-react";

import { useState } from "react";

interface CopyBlockProps {
  value: string;
  /** Accessible label for the copy button. Defaults to "Copy". */
  title?: string;
}

/**
 * A monospace block with a copy button. Long install commands scroll
 * horizontally rather than wrapping, so the command stays selectable as one
 * line if the user prefers to copy by hand.
 */
export function CopyBlock({ value, title }: CopyBlockProps) {
  // Keyed by the value that was copied rather than a bare boolean: switching
  // harness or scope swaps `value` under us, and a stale "Copied" would claim
  // the clipboard holds a command it doesn't.
  const [copiedValue, setCopiedValue] = useState<string | null>(null);
  const [failedValue, setFailedValue] = useState<string | null>(null);
  const copied = copiedValue === value;

  async function handleCopy() {
    if (!(await copyToClipboard(value))) {
      setCopiedValue(null);
      setFailedValue(value);
      return;
    }

    setFailedValue(null);
    setCopiedValue(value);
    setTimeout(() => {
      setCopiedValue(current => (current === value ? null : current));
    }, 2000);
  }

  return (
    <div className="relative">
      <pre className="w-full overflow-x-auto rounded-lg bg-muted p-3 pr-24 font-mono text-2xs text-foreground">
        <code>{value}</code>
      </pre>
      <Button
        appearance={Appearance.Hollow}
        size="sm"
        onClick={handleCopy}
        title={title ?? "Copy"}
        aria-label={copied ? "Copied" : (title ?? "Copy")}
        className="absolute right-2 top-2 bg-background"
      >
        {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
        {copied ? "Copied" : "Copy"}
      </Button>
      {failedValue === value && (
        <p role="status" className="mt-1 text-xs text-muted-foreground">
          Couldn’t copy. Select the text and copy it manually.
        </p>
      )}
    </div>
  );
}
