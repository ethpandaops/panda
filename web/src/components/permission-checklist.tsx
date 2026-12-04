import { useId } from "react";
import { Checkbox } from "@/components/ui/checkbox";
import type { Access, Permissions } from "@/lib/api";
import { hasData, NODES, withoutAllData } from "@/lib/permissions";
import { cn } from "@/lib/utils";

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

  return (
    <div className="space-y-6">
      <Group
        legend="Data"
        disabled={disabled}
        empty={hasData(access) ? null : "There is no data you can give this agent."}
      >
        <Row
          label="All data you can read, including new datasources"
          checked={value.all_data}
          onChange={(on) =>
            onChange(on ? { ...value, all_data: true } : withoutAllData(value, access))
          }
        />
        {access.datasources.map((d) => (
          <Row
            key={d.id}
            nested
            label={d.name}
            meta={d.type}
            description={datasourceSummary(d)}
            covered={value.all_data}
            checked={value.datasources.includes(d.id)}
            onChange={(on) =>
              onChange({ ...value, datasources: toggle(value.datasources, d.id, on) })
            }
          />
        ))}
        {access.features.includes(NODES) ? (
          <Row
            nested
            label="Beacon and execution nodes"
            description="Call node APIs on devnets and testnets"
            covered={value.all_data}
            {...feature(NODES)}
          />
        ) : null}
      </Group>

      <Group
        legend="Actions"
        disabled={disabled}
        empty={
          access.workflows.length > 0 ||
          access.features.includes("faucet") ||
          access.features.includes("uploads")
            ? null
            : "There are no actions you can give this agent."
        }
      >
        {access.workflows.map((w) => (
          <Row
            key={w.id}
            label={`Run ${w.id}`}
            description={w.description}
            checked={value.workflows.includes(w.id)}
            onChange={(on) => onChange({ ...value, workflows: toggle(value.workflows, w.id, on) })}
          />
        ))}
        {access.features.includes("faucet") ? (
          <Row
            label="Fund addresses from the faucet"
            description="Send testnet ETH to addresses it chooses"
            {...feature("faucet")}
          />
        ) : null}
        {access.features.includes("uploads") ? (
          <Row
            label="Upload files"
            description="Share files such as reports through a preview link"
            {...feature("uploads")}
          />
        ) : null}
      </Group>
    </div>
  );
}

function Group({
  legend,
  disabled,
  empty,
  children,
}: {
  legend: string;
  disabled: boolean;
  empty: string | null;
  children: React.ReactNode;
}) {
  return (
    <fieldset disabled={disabled}>
      <legend className="text-sm leading-5 font-medium">{legend}</legend>
      {empty ? (
        <p className="mt-1.5 text-[13px] leading-5 text-muted-foreground">{empty}</p>
      ) : (
        <div className="mt-3 divide-y rounded-lg border">{children}</div>
      )}
    </fieldset>
  );
}

function Row({
  label,
  meta,
  description,
  checked,
  covered = false,
  nested = false,
  onChange,
}: {
  label: string;
  meta?: string;
  description?: string;
  checked: boolean;
  covered?: boolean;
  nested?: boolean;
  onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className={cn(
        "flex items-start gap-3 py-3 pr-4 transition-colors first:rounded-t-lg last:rounded-b-lg",
        nested ? "pl-11" : "pl-4",
        covered ? "cursor-default" : "cursor-pointer hover:bg-muted/40",
      )}
    >
      <Checkbox
        id={id}
        checked={covered || checked}
        disabled={covered}
        onCheckedChange={(v) => onChange(v === true)}
        className="mt-0.5 bg-background"
        aria-labelledby={`${id}-label`}
        aria-describedby={description ? `${id}-desc` : undefined}
      />
      <span className="min-w-0 flex-1">
        <span id={`${id}-label`} className="flex flex-wrap items-baseline gap-x-2">
          <span className="min-w-0 text-sm leading-5 font-medium break-words">{label}</span>
          {meta ? (
            <span className="text-[13px] leading-5 text-muted-foreground">{meta}</span>
          ) : null}
        </span>
        {description ? (
          <span
            id={`${id}-desc`}
            className="mt-0.5 block text-[13px] leading-5 text-muted-foreground"
          >
            {description}
          </span>
        ) : null}
      </span>
    </label>
  );
}

function datasourceSummary(d: { description?: string; datasets?: string[] }) {
  if (d.datasets?.length) return d.datasets.join(", ");
  const first = d.description?.split(/(?<=\.)\s|\n|:\s/)[0]?.trim();
  return first ? first.replace(/\.$/, "") : undefined;
}
