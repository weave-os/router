"use client";

import { formatDistanceToNowStrict } from "date-fns";

import {
  type DateRange,
  RouterMetricGroup,
  RouterMetricType,
  type RouterReportSummary,
  RouterRoutingState,
  useRouterDrillDown,
} from "../../data";
import { useRouterReportSummary } from "../../data/useRouterMetricSeries";
import { cn } from "../../tools/cn";
import { formatBigDecimal, formatRouterModelName, formatUSD } from "../../tools/format";
import { LoadState } from "../../tools/LoadState";
import { TypographyRole } from "../../tools/typography";
import { Icon } from "../atoms/Icon";
import { MetricValue } from "../atoms/MetricValue";
import { Skeleton } from "../atoms/Skeleton";
import { CHART_CARD_TITLE_CLASS } from "../ChartCard";
import { ErrorCard } from "../ErrorCard";
import { LoadStateWrapper } from "../LoadStateWrapper";
import { Tooltip } from "../molecules/Tooltip";

export enum RouterSummaryCard {
  RouterSpend = "router-spend",
  Requests = "requests",
  Savings = "savings",
  Tokens = "tokens",
  TotalSpend = "total-spend",
}

export const SPEND_SUMMARY_CARDS: ReadonlySet<RouterSummaryCard> = new Set([
  RouterSummaryCard.TotalSpend,
  RouterSummaryCard.RouterSpend,
  RouterSummaryCard.Savings,
]);

export const ACTIVITY_SUMMARY_CARDS: ReadonlySet<RouterSummaryCard> = new Set([
  RouterSummaryCard.Requests,
  RouterSummaryCard.Tokens,
]);

const CARD_LABEL: Readonly<Record<RouterSummaryCard, string>> = {
  [RouterSummaryCard.RouterSpend]: "Router spend",
  [RouterSummaryCard.Requests]: "Requests",
  [RouterSummaryCard.Savings]: "Saved vs comparison model",
  [RouterSummaryCard.Tokens]: "Tokens",
  [RouterSummaryCard.TotalSpend]: "Total spend",
};

const CARD_ORDER: readonly RouterSummaryCard[] = [
  RouterSummaryCard.TotalSpend,
  RouterSummaryCard.RouterSpend,
  RouterSummaryCard.Savings,
  RouterSummaryCard.Requests,
  RouterSummaryCard.Tokens,
];

function savingsExplanation(comparisonModel: string) {
  return (
    `Compared with sending every request to ${comparisonModel}, adjusted for measured token ` +
    `use and task success. Passthrough, forced, utility, subscription and unmeasured requests ` +
    `add no savings.`
  );
}

/**
 * Explains what the Tokens card counts. Its total is input + output only, while the Individuals
 * table also counts cache reads and writes, so without this the two can differ several times over
 * for the same requests.
 */
export function tokensExplanation(
  summary: Pick<RouterReportSummary, "cacheCreationTokens" | "cacheReadTokens">,
) {
  const base = "Input and output tokens. Cache reads and writes are not included";
  const { cacheCreationTokens, cacheReadTokens } = summary;
  const breakdown =
    cacheReadTokens == null || cacheCreationTokens == null
      ? ""
      : ` (${formatBigDecimal(cacheReadTokens)} cache read, ${formatBigDecimal(cacheCreationTokens)} cache write in this range)`;
  return `${base}${breakdown}. Per-person totals on the Individuals page include all four.`;
}

export interface RouterDashboardStatsProps {
  cards: ReadonlySet<RouterSummaryCard>;
  className?: string;
  /** Where "How we measure" on the savings card links to. */
  methodologyHref?: string;
  range: DateRange;
}

const SESSION_DRILL_DOWN = {
  granularity: null,
  group: RouterMetricGroup.CostType,
  type: RouterMetricType.Cost,
};

/** The stat cards above each overview tab: totals for the selected range. */
export function RouterDashboardStats({
  cards,
  className,
  methodologyHref,
  range,
}: RouterDashboardStatsProps) {
  const summaryState = useRouterReportSummary(range);
  const routedSpend = LoadState.map(
    useRouterReportSummary(range, RouterRoutingState.Routed),
    routed => routed.totalCostUSD,
  );
  const visible = CARD_ORDER.filter(card => cards.has(card));
  const sessionsDrillDown = useRouterDrillDown({ ...SESSION_DRILL_DOWN, range });
  const routedDrillDown = useRouterDrillDown({
    ...SESSION_DRILL_DOWN,
    range,
    routingState: RouterRoutingState.Routed,
  });
  const openSessions = sessionsDrillDown.openDrillDown;
  const openRoutedSessions = routedDrillDown.openDrillDown;

  return (
    <>
      <div
        aria-live="polite"
        className={cn(
          "grid grid-cols-1 gap-2.5 @xl:grid-cols-[repeat(auto-fit,minmax(12rem,1fr))]",
          className,
        )}
      >
        <LoadStateWrapper
          state={summaryState}
          loading={visible.map(card => (
            <StatCard
              key={card}
              label={CARD_LABEL[card]}
              loading
              onClick={card === RouterSummaryCard.RouterSpend ? openRoutedSessions : openSessions}
              size={
                ACTIVITY_SUMMARY_CARDS.has(card) ? TypographyRole.Display : TypographyRole.PageTitle
              }
              value="—"
            />
          ))}
          error={() => (
            <ErrorCard
              className="col-span-full"
              title="Could not load router totals"
              description="Refresh to try again."
            />
          )}
        >
          {summary => {
            const hasBenchmark = summary.comparisonModel !== "";
            const comparisonModel = hasBenchmark
              ? formatRouterModelName(summary.comparisonModel)
              : "the comparison model";
            const savingsRate =
              hasBenchmark && summary.comparisonCostUSD > 0
                ? (summary.savingsUSD / summary.comparisonCostUSD) * 100
                : null;
            let savingsSub = "Comparison model unavailable";
            if (hasBenchmark && savingsRate == null) {
              savingsSub = "No comparison API cost in this period";
            } else if (savingsRate != null && summary.savingsUSD >= 0) {
              savingsSub = `${savingsRate.toFixed(1)}% saved vs ${comparisonModel}`;
            } else if (savingsRate != null) {
              savingsSub = `${Math.abs(savingsRate).toFixed(1)}% extra vs ${comparisonModel}`;
            }
            const avgTokens =
              summary.requestCount > 0 ? summary.totalTokens / summary.requestCount : null;
            return (
              <>
                {cards.has(RouterSummaryCard.TotalSpend) && (
                  <StatCard
                    label="Total spend"
                    onClick={openSessions}
                    sub="Estimated API cost; subscription requests $0"
                    value={formatUSD(summary.totalCostUSD)}
                  />
                )}
                {cards.has(RouterSummaryCard.RouterSpend) && (
                  <LoadStateWrapper
                    state={routedSpend}
                    loading={
                      <StatCard
                        label="Router spend"
                        loading
                        onClick={openRoutedSessions}
                        value="—"
                      />
                    }
                    error={() => (
                      <ErrorCard
                        title="Could not load router spend"
                        description="Refresh to try again."
                      />
                    )}
                  >
                    {routed => (
                      <StatCard
                        label="Router spend"
                        onClick={openRoutedSessions}
                        sub="Routed users only; passthrough users excluded"
                        value={formatUSD(routed)}
                      />
                    )}
                  </LoadStateWrapper>
                )}
                {cards.has(RouterSummaryCard.Savings) && (
                  <StatCard
                    accent={
                      !hasBenchmark ? "default" : summary.savingsUSD >= 0 ? "success" : "danger"
                    }
                    label={
                      hasBenchmark
                        ? `${summary.savingsUSD < 0 ? "Extra cost" : "Saved"} vs ${comparisonModel}`
                        : "Saved vs comparison model"
                    }
                    onClick={openSessions}
                    methodologyHref={methodologyHref}
                    sub={savingsSub}
                    tooltip={savingsExplanation(comparisonModel)}
                    value={hasBenchmark ? formatUSD(Math.abs(summary.savingsUSD)) : "—"}
                  />
                )}
                {cards.has(RouterSummaryCard.Requests) && (
                  <StatCard
                    label="Requests"
                    onClick={openSessions}
                    note="Requests appear once they complete, usually within a minute"
                    size={TypographyRole.Display}
                    sub={
                      summary.lastRequestAt == null
                        ? undefined
                        : `Latest request started ${formatDistanceToNowStrict(
                            new Date(summary.lastRequestAt),
                            { addSuffix: true },
                          )}`
                    }
                    value={formatBigDecimal(summary.requestCount)}
                  />
                )}
                {cards.has(RouterSummaryCard.Tokens) && (
                  <StatCard
                    label="Tokens"
                    onClick={openSessions}
                    size={TypographyRole.Display}
                    sub={avgTokens == null ? undefined : `${formatBigDecimal(avgTokens)} avg / req`}
                    tooltip={tokensExplanation(summary)}
                    value={formatBigDecimal(summary.totalTokens)}
                  />
                )}
              </>
            );
          }}
        </LoadStateWrapper>
      </div>
      {sessionsDrillDown.drillDownModal}
      {routedDrillDown.drillDownModal}
    </>
  );
}

interface StatCardProps {
  accent?: "danger" | "default" | "success";
  label: string;
  loading?: boolean;
  methodologyHref?: string;
  note?: string;
  /** Opens the router sessions behind the card's total. */
  onClick?: () => void;
  size?: TypographyRole.Display | TypographyRole.PageTitle;
  sub?: string;
  tooltip?: string;
  value: string;
}

function StatCard({
  accent = "default",
  label,
  loading = false,
  methodologyHref,
  note,
  onClick,
  size = TypographyRole.PageTitle,
  sub,
  tooltip,
  value,
}: StatCardProps) {
  const accentClass =
    accent === "success"
      ? "text-wv-status-success"
      : accent === "danger"
        ? "text-wv-status-danger"
        : "text-wv-primary";
  const Container = onClick == null ? "div" : "button";
  // A card with a tooltip but no action still takes focus, so keyboard users can open the tooltip.
  const focusableWithoutAction = onClick == null && tooltip != null;
  const card = (
    <Container
      {...(onClick == null ? {} : { onClick, type: "button" as const })}
      {...(focusableWithoutAction ? { tabIndex: 0 } : {})}
      className={cn(
        "card-default surface-card flex flex-col rounded-lg p-4 text-left",
        onClick != null && "transition-colors hover:bg-wv-hover",
        (onClick != null || focusableWithoutAction) &&
          "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-wv-focus",
      )}
    >
      <span
        className={cn(
          CHART_CARD_TITLE_CLASS,
          "text-card-title text-[var(--wv-card-heading)]",
          methodologyHref != null && "pr-28",
        )}
      >
        {label}
        {tooltip != null && <Icon type="Info" className="size-3.5" aria-hidden />}
      </span>
      <span className="mt-2 block">
        {loading ? (
          <Skeleton.Text
            as="span"
            size={size === TypographyRole.Display ? "h1" : "h3"}
            className="block w-24"
          />
        ) : (
          <MetricValue
            className={cn("block tracking-tight", accentClass)}
            size={size}
            value={value}
          />
        )}
        {sub != null && !loading && (
          <span className="mt-1 block text-caption text-wv-secondary" title={sub}>
            {sub}
          </span>
        )}
        {note != null && !loading && (
          <span aria-live="polite" className="mt-0.5 block text-caption italic text-wv-secondary">
            {note}
          </span>
        )}
      </span>
    </Container>
  );
  const explainedCard =
    tooltip == null ? (
      card
    ) : (
      <Tooltip content={tooltip} contentClassName="max-w-xs" interactiveChild>
        {card}
      </Tooltip>
    );
  if (methodologyHref == null) return explainedCard;
  return (
    <div className="relative flex flex-col">
      {explainedCard}
      <a
        href={methodologyHref}
        target="_blank"
        rel="noreferrer"
        className="absolute right-2 top-2 flex min-h-11 items-center rounded px-2 text-caption text-wv-secondary underline underline-offset-2 transition-colors hover:text-wv-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-wv-focus"
      >
        How we measure
      </a>
    </div>
  );
}
