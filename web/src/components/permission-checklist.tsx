import { DropletsIcon, GaugeIcon, ServerIcon, UploadIcon, type LucideIcon } from "lucide-react";
import { useId, type ReactNode } from "react";
import { siClickhouse, siEthereum, siGithub, siPrometheus, type SimpleIcon } from "simple-icons";
import { Checkbox } from "@/components/ui/checkbox";
import { Switch } from "@/components/ui/switch";
import type { Access, Permissions } from "@/lib/api";
import { CLUSTERS, hasData, NODES, withoutAllData } from "@/lib/permissions";
import { cn } from "@/lib/utils";

type Datasource = Access["datasources"][number];

type Logo = { brand: SimpleIcon; tinted?: boolean; dark?: boolean } | { icon: LucideIcon };

const sourceTypes: Record<string, { title: string; logo: Logo }> = {
  clickhouse: { title: "ClickHouse", logo: { brand: siClickhouse, tinted: true, dark: true } },
  prometheus: { title: "Prometheus", logo: { brand: siPrometheus, tinted: true } },
  benchmarkoor: { title: "Benchmarkoor", logo: { icon: GaugeIcon } },
};

function toggle(list: string[], id: string, on: boolean) {
  return on ? [...new Set([...list, id])] : list.filter((x) => x !== id);
}

export function PermissionChecklist({
  access,
  value,
  onChange,
  disabled = false,
}: {
  access: Access;
  value: Permissions;
  onChange: (value: Permissions) => void;
  disabled?: boolean;
}) {
  const feature = (id: string) => ({
    checked: value.features.includes(id),
    onChange: (on: boolean) => onChange({ ...value, features: toggle(value.features, id, on) }),
  });

  const groups = groupByType(access.datasources);
  const hasActions =
    access.workflows.length > 0 ||
    access.features.includes("faucet") ||
    access.features.includes("uploads") ||
    access.features.includes(CLUSTERS);

  return (
    <div className="space-y-6">
      <Section
        legend="Data"
        disabled={disabled}
        empty={hasData(access) ? null : "There is no data you can give this agent."}
      >
        <AllDataSwitch
          checked={value.all_data}
          onChange={(on) =>
            onChange(on ? { ...value, all_data: true } : withoutAllData(value, access))
          }
        />
        {groups.map(({ type, items }) => {
          const meta = sourceTypes[type] ?? { title: type, logo: { icon: GaugeIcon } };
          return (
            <SourceGroup key={type} title={meta.title} logo={meta.logo}>
              {items.map((d) => (
                <Row
                  key={d.id}
                  label={d.name}
                  aside={d.datasets?.map((name) => (
                    <DatasetChip key={name} name={name} />
                  ))}
                  covered={value.all_data}
                  checked={value.datasources.includes(d.id)}
                  onChange={(on) =>
                    onChange({ ...value, datasources: toggle(value.datasources, d.id, on) })
                  }
                >
                  {d.datasets?.length ? null : <Summary description={d.description} />}
                </Row>
              ))}
            </SourceGroup>
          );
        })}
        {access.features.includes(NODES) ? (
          <SourceGroup title="Ethereum nodes" logo={{ brand: siEthereum }}>
            <Row
              label="Beacon and execution node APIs"
              plain
              covered={value.all_data}
              {...feature(NODES)}
            >
              <Detail>Read-only calls to devnet and testnet nodes</Detail>
            </Row>
          </SourceGroup>
        ) : null}
      </Section>

      <Section
        legend="Actions"
        disabled={disabled}
        empty={hasActions ? null : "There are no actions you can give this agent."}
      >
        {access.workflows.length > 0 ? (
          <SourceGroup title="GitHub workflows" logo={{ brand: siGithub }}>
            {access.workflows.map((w) => (
              <Row
                key={w.id}
                label={w.id}
                checked={value.workflows.includes(w.id)}
                onChange={(on) =>
                  onChange({ ...value, workflows: toggle(value.workflows, w.id, on) })
                }
              >
                {w.description ? <Detail>{w.description}</Detail> : null}
              </Row>
            ))}
          </SourceGroup>
        ) : null}
        {access.features.includes("faucet") ? (
          <SourceGroup title="Faucet" logo={{ icon: DropletsIcon }}>
            <Row label="Fund addresses from the faucet" plain {...feature("faucet")}>
              <Detail>Send testnet ETH to addresses it chooses</Detail>
            </Row>
          </SourceGroup>
        ) : null}
        {access.features.includes("uploads") ? (
          <SourceGroup title="Uploads" logo={{ icon: UploadIcon }}>
            <Row label="Upload files" plain {...feature("uploads")}>
              <Detail>Share files such as reports through a preview link</Detail>
            </Row>
          </SourceGroup>
        ) : null}
        {access.features.includes(CLUSTERS) ? (
          <SourceGroup title="Clusters and servers" logo={{ icon: ServerIcon }}>
            <Row label="Run kubectl and SSH commands" plain {...feature(CLUSTERS)}>
              <Detail>
                Uses your agent access, including shells in app pods. You approve it when the agent
                first needs it, and again every 8 hours.
              </Detail>
            </Row>
          </SourceGroup>
        ) : null}
      </Section>
    </div>
  );
}

function groupByType(datasources: Datasource[]) {
  const order = Object.keys(sourceTypes);
  const groups = new Map<string, Datasource[]>();
  for (const d of datasources) groups.set(d.type, [...(groups.get(d.type) ?? []), d]);
  return [...groups.entries()]
    .map(([type, items]) => ({ type, items }))
    .sort((a, b) => rank(order, a.type) - rank(order, b.type));
}

function rank(order: string[], type: string) {
  const i = order.indexOf(type);
  return i === -1 ? order.length : i;
}

function Section({
  legend,
  disabled,
  empty,
  children,
}: {
  legend: string;
  disabled: boolean;
  empty: string | null;
  children: ReactNode;
}) {
  return (
    <fieldset disabled={disabled}>
      <legend className="text-sm leading-5 font-medium">{legend}</legend>
      {empty ? (
        <p className="mt-1.5 text-[13px] leading-5 text-muted-foreground">{empty}</p>
      ) : (
        <div className="mt-3 divide-y overflow-hidden rounded-lg border bg-card">{children}</div>
      )}
    </fieldset>
  );
}

function AllDataSwitch({
  checked,
  onChange,
}: {
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className="flex cursor-pointer items-center gap-4 bg-muted/40 px-4 py-3.5 transition-colors hover:bg-muted/60"
    >
      <span className="min-w-0 flex-1">
        <span className="block text-sm leading-5 font-medium">All data you can read</span>
        <span className="block text-[13px] leading-5 text-muted-foreground">
          {checked ? "Includes datasources added later" : "Pick datasources below"}
        </span>
      </span>
      <Switch id={id} checked={checked} onCheckedChange={onChange} />
    </label>
  );
}

function SourceGroup({
  title,
  logo,
  children,
}: {
  title: string;
  logo: Logo;
  children: ReactNode;
}) {
  return (
    <div className="px-4 pt-3 pb-1">
      <div className="flex h-7 items-center gap-2.5">
        <LogoTile logo={logo} />
        <span className="text-[13px] leading-5 font-medium text-muted-foreground">{title}</span>
      </div>
      <div className="mt-1">{children}</div>
    </div>
  );
}

function Row({
  label,
  plain = false,
  aside,
  checked,
  covered = false,
  onChange,
  children,
}: {
  label: string;
  plain?: boolean;
  aside?: ReactNode;
  checked: boolean;
  covered?: boolean;
  onChange: (on: boolean) => void;
  children?: ReactNode;
}) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className={cn(
        "-mx-2 flex items-start gap-3 rounded-md px-2 py-2.5 transition-colors",
        covered ? "cursor-default" : "cursor-pointer hover:bg-muted/50",
      )}
    >
      <Checkbox
        id={id}
        checked={covered || checked}
        disabled={covered}
        onCheckedChange={(v) => onChange(v === true)}
        className="mt-0.5 bg-background disabled:opacity-60"
        aria-labelledby={`${id}-label`}
      />
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span
            id={`${id}-label`}
            className={cn(
              "leading-5 font-medium break-words",
              plain ? "text-sm" : "font-mono text-[13px]",
              covered && "text-foreground/80",
            )}
          >
            {label}
          </span>
          {aside ? <span className="ml-auto flex flex-wrap gap-1.5">{aside}</span> : null}
        </span>
        {children}
      </span>
    </label>
  );
}

function DatasetChip({ name }: { name: string }) {
  return (
    <span className="inline-flex h-5 items-center rounded border bg-background px-1.5 font-mono text-[11.5px] leading-none text-muted-foreground">
      {name}
    </span>
  );
}

function Summary({ description }: { description?: string }) {
  const summary = firstSentence(description);
  return summary ? <Detail>{summary}</Detail> : null;
}

function Detail({ children }: { children: ReactNode }) {
  return (
    <span className="mt-0.5 block text-[13px] leading-5 text-muted-foreground">{children}</span>
  );
}

function LogoTile({ logo }: { logo: Logo }) {
  return (
    <span
      aria-hidden
      className={cn(
        "flex size-7 shrink-0 items-center justify-center rounded-md border",
        "brand" in logo && logo.dark ? "border-transparent bg-[#151515]" : "bg-background",
      )}
    >
      {"brand" in logo ? (
        <svg
          viewBox="0 0 24 24"
          className="size-4"
          fill={logo.tinted ? `#${logo.brand.hex}` : "currentColor"}
        >
          <path d={logo.brand.path} />
        </svg>
      ) : (
        <logo.icon className="size-4 text-muted-foreground" strokeWidth={1.75} />
      )}
    </span>
  );
}

function firstSentence(description?: string) {
  const first = description?.split(/(?<=\.)\s|\n|:\s/)[0]?.trim();
  return first ? first.replace(/\.$/, "") : undefined;
}
