"use client";

import { Button } from "@/shared/components/molecules/Button";
import { Appearance } from "@/shared/components/types";
import { copyToClipboard } from "@/shared/tools/clipboard";

import { Check, Copy } from "lucide-react";

import { useRef, useState } from "react";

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
  const latestAttempt = useRef(0);
  const copied = copiedValue === value;

  async function handleCopy() {
    const attempt = ++latestAttempt.current;
    setCopiedValue(null);
    const succeeded = await copyToClipboard(value);
    if (attempt !== latestAttempt.current) return;

    if (!succeeded) {
      setFailedValue(value);
      return;
    }

    setFailedValue(null);
    setCopiedValue(value);
    setTimeout(() => {
      if (attempt === latestAttempt.current) setCopiedValue(null);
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
      <p role="status" className="mt-1 text-xs text-muted-foreground empty:mt-0">
        {failedValue === value ? "Couldn’t copy. Select the text and copy it manually." : ""}
      </p>
    </div>
  );
}
