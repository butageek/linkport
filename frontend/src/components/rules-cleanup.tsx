import type { Browser, RuleAuditRef, RuleAuditReport } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

const BLOCK = "block";
const RESOLVE = "resolve";

function ruleLabel(entry: RuleAuditRef): string {
  return entry.name || "(unnamed)";
}

function targetLabel(
  entry: RuleAuditRef,
  browsers: Record<string, Browser>,
): string {
  if (entry.target === BLOCK) return "blocked";
  if (entry.target === RESOLVE) return "follows redirects";
  const name = browsers[entry.target]?.display_name ?? entry.target;
  return entry.incognito ? `${name} (private)` : name;
}

function MatcherBadges({ entry }: { entry: RuleAuditRef }) {
  if (entry.matchers.length === 0) {
    return <Badge variant="outline">any URL</Badge>;
  }
  return (
    <div className="flex flex-wrap gap-1">
      {entry.matchers.map((m) => (
        <Badge key={m} variant="outline">
          {m}
        </Badge>
      ))}
    </div>
  );
}

function CountBadge({
  label,
  count,
}: {
  label: string;
  count: number | null;
}) {
  return (
    <Badge variant={count ? "secondary" : "outline"}>
      {label}: {count === null ? "—" : count}
    </Badge>
  );
}

interface RulesCleanupCardProps {
  audit: RuleAuditReport;
  browsers: Record<string, Browser>;
  busy: boolean;
  onFixAll: (remove: number[]) => void | Promise<void>;
  onClose: () => void;
}

export function RulesCleanupCard({
  audit,
  browsers,
  busy,
  onFixAll,
  onClose,
}: RulesCleanupCardProps) {
  const hasFindings =
    audit.duplicates.length > 0 ||
    audit.conflicts.length > 0 ||
    audit.dead.length > 0;

  const remove = new Set<number>();
  for (const group of audit.duplicates) {
    for (const r of group.remove) remove.add(r.index);
  }
  for (const group of audit.conflicts) {
    for (const r of group.rules.slice(1)) remove.add(r.index);
  }
  for (const r of audit.dead) remove.add(r.index);
  const removable = [...remove].sort((a, b) => a - b);

  return (
    <Card>
      <CardHeader>
        <div className="flex items-start justify-between gap-3">
          <div className="flex flex-col gap-1.5">
            <CardTitle>Clean up report</CardTitle>
            <CardDescription>
              Static check of enabled rules; routing history is not needed.
              Disabled rules are ignored.
            </CardDescription>
          </div>
          <Button variant="ghost" size="sm" onClick={onClose}>
            Close
          </Button>
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        <div className="flex flex-wrap gap-2">
          <CountBadge label="Dead rules" count={audit.dead.length} />
          <CountBadge label="Duplicate groups" count={audit.duplicates.length} />
          <CountBadge label="Conflicts" count={audit.conflicts.length} />
        </div>

        {!hasFindings && (
          <p className="text-sm text-muted-foreground">
            Nothing to clean up — no dead, duplicate, or conflicting enabled
            rules found.
          </p>
        )}

        {audit.dead.length > 0 && (
          <section className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">Dead rules</h3>
            <p className="text-xs text-muted-foreground">
              Enabled rules that can never work — missing browser targets,
              invalid matchers, or matchers that cannot match a URL.
            </p>
            {audit.dead.map((r) => (
              <div key={r.index} className="flex flex-col gap-1.5 rounded-md border p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium">{ruleLabel(r)}</span>
                  <Badge variant="secondary">{targetLabel(r, browsers)}</Badge>
                </div>
                <MatcherBadges entry={r} />
                {r.reasons && r.reasons.length > 0 && (
                  <ul className="list-disc pl-4 text-xs text-destructive">
                    {r.reasons.map((reason) => (
                      <li key={reason}>{reason}</li>
                    ))}
                  </ul>
                )}
              </div>
            ))}
          </section>
        )}

        {audit.duplicates.length > 0 && (
          <section className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">Duplicate rules</h3>
            <p className="text-xs text-muted-foreground">
              Rules with identical matchers and targets can be merged into one.
            </p>
            {audit.duplicates.map((group, gi) => (
              <div key={gi} className="flex flex-col gap-1.5 rounded-md border p-3">
                <MatcherBadges entry={group.keep} />
                <p className="text-sm">
                  <span className="font-medium">{ruleLabel(group.keep)}</span>{" "}
                  <span className="text-muted-foreground">
                    ({targetLabel(group.keep, browsers)}) duplicates{" "}
                    {group.remove.map(ruleLabel).join(", ")}
                  </span>
                </p>
              </div>
            ))}
          </section>
        )}

        {audit.conflicts.length > 0 && (
          <section className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">Conflicting rules</h3>
            <p className="text-xs text-muted-foreground">
              Same matchers but different targets. Only the first enabled rule
              can match; the rest never fire. Fix all keeps the highest-priority
              rule.
            </p>
            {audit.conflicts.map((group, gi) => (
              <div key={gi} className="flex flex-col gap-2 rounded-md border p-3">
                <MatcherBadges entry={group.rules[0]} />
                <ul className="flex flex-col gap-1">
                  {group.rules.map((r, ri) => (
                    <li
                      key={r.index}
                      className="flex flex-wrap items-center gap-2 text-sm"
                    >
                      <span className="font-medium">{ruleLabel(r)}</span>
                      <Badge variant="secondary">
                        {targetLabel(r, browsers)}
                      </Badge>
                      <span className="text-xs text-muted-foreground">
                        {ri === 0 ? "wins (highest priority)" : "never matches"}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </section>
        )}

        {hasFindings && (
          <div className="flex flex-wrap items-center gap-3">
            <Button
              onClick={() => void onFixAll(removable)}
              disabled={busy || removable.length === 0}
            >
              Fix all ({removable.length}{" "}
              {removable.length === 1 ? "rule" : "rules"})
            </Button>
            <span className="text-xs text-muted-foreground">
              Removes dead rules, duplicate copies, and lower-priority
              conflicting rules.
            </span>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
