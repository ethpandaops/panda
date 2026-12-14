import {
  flexRender,
  getCoreRowModel,
  getFilteredRowModel,
  getPaginationRowModel,
  getSortedRowModel,
  useReactTable,
  type ColumnDef,
  type PaginationState,
  type RowData,
  type SortingState,
} from "@tanstack/react-table";
import {
  ArrowDownIcon,
  ArrowUpIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  ChevronsUpDownIcon,
  SearchIcon,
} from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";

declare module "@tanstack/react-table" {
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  interface ColumnMeta<TData extends RowData, TValue> {
    numeric?: boolean;
    wide?: boolean;
    first?: boolean;
    last?: boolean;
    cellClassName?: string;
  }
}

export type TableState = { sorting: SortingState; pagination: PaginationState; search: string };

const PAGE_SIZES = [10, 25, 50, 100];

export function DataTable<T>({
  columns,
  data,
  rowId,
  state,
  onStateChange,
  total,
  loading,
  empty,
  searchPlaceholder,
  filters,
  footer = true,
  rowClassName,
}: {
  columns: ColumnDef<T>[];
  data: T[];
  rowId: (row: T) => string;
  state: TableState;
  onStateChange: (state: TableState) => void;
  total?: number;
  loading?: boolean;
  empty: ReactNode;
  searchPlaceholder?: string;
  filters?: ReactNode;
  footer?: boolean;
  rowClassName?: (row: T) => string | undefined;
}) {
  const manual = total !== undefined;
  // eslint-disable-next-line react-hooks/incompatible-library
  const table = useReactTable({
    data,
    columns,
    getRowId: rowId,
    state: { sorting: state.sorting, pagination: state.pagination, globalFilter: state.search },
    onSortingChange: (u) => {
      const sorting = typeof u === "function" ? u(state.sorting) : u;
      onStateChange({ ...state, sorting, pagination: { ...state.pagination, pageIndex: 0 } });
    },
    onPaginationChange: (u) => {
      onStateChange({
        ...state,
        pagination: typeof u === "function" ? u(state.pagination) : u,
      });
    },
    manualSorting: manual,
    manualPagination: manual,
    manualFiltering: manual,
    rowCount: total,
    enableSortingRemoval: false,
    sortDescFirst: true,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: manual ? undefined : getSortedRowModel(),
    getFilteredRowModel: manual ? undefined : getFilteredRowModel(),
    getPaginationRowModel: manual ? undefined : getPaginationRowModel(),
  });

  const rowCount = manual ? total : table.getFilteredRowModel().rows.length;
  const rows = table.getRowModel().rows;
  const { pageIndex, pageSize } = state.pagination;
  const from = rowCount === 0 ? 0 : pageIndex * pageSize + 1;
  const to = Math.min(rowCount, (pageIndex + 1) * pageSize);

  return (
    <div>
      {searchPlaceholder || filters ? (
        <div className="flex flex-col gap-2 border-b px-5 py-3 sm:flex-row sm:items-center">
          {searchPlaceholder ? (
            <SearchInput
              value={state.search}
              placeholder={searchPlaceholder}
              onChange={(search) =>
                onStateChange({
                  ...state,
                  search,
                  pagination: { ...state.pagination, pageIndex: 0 },
                })
              }
            />
          ) : null}
          {filters ? <div className="flex items-center gap-2 sm:ml-auto">{filters}</div> : null}
        </div>
      ) : null}
      <div className={cn("transition-opacity", loading && "opacity-60")}>
        <Table>
          <TableHeader>
            {table.getHeaderGroups().map((group) => (
              <TableRow key={group.id} className="hover:bg-transparent">
                {group.headers.map((header) => {
                  const meta = header.column.columnDef.meta;
                  const sorted = header.column.getIsSorted();
                  return (
                    <TableHead
                      key={header.id}
                      aria-sort={
                        sorted === "asc"
                          ? "ascending"
                          : sorted === "desc"
                            ? "descending"
                            : undefined
                      }
                      className={cn(
                        "h-10",
                        meta?.numeric && "text-right",
                        meta?.wide && "hidden md:table-cell",
                        meta?.first && "pl-5",
                        meta?.last && "pr-5",
                      )}
                    >
                      {header.column.getCanSort() ? (
                        <button
                          type="button"
                          onClick={header.column.getToggleSortingHandler()}
                          className={cn(
                            "-mx-1.5 inline-flex h-7 items-center gap-1 rounded-md px-1.5 outline-none hover:bg-muted hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50",
                            meta?.numeric && "flex-row-reverse",
                            sorted && "text-foreground",
                          )}
                        >
                          {flexRender(header.column.columnDef.header, header.getContext())}
                          {sorted === "asc" ? (
                            <ArrowUpIcon className="size-3.5" aria-hidden />
                          ) : sorted === "desc" ? (
                            <ArrowDownIcon className="size-3.5" aria-hidden />
                          ) : (
                            <ChevronsUpDownIcon className="size-3.5 opacity-40" aria-hidden />
                          )}
                        </button>
                      ) : (
                        flexRender(header.column.columnDef.header, header.getContext())
                      )}
                    </TableHead>
                  );
                })}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {rows.length === 0 ? (
              <TableRow className="hover:bg-transparent">
                <TableCell
                  colSpan={columns.length}
                  className="py-10 text-center text-sm text-muted-foreground"
                >
                  {loading ? "Loading…" : empty}
                </TableCell>
              </TableRow>
            ) : (
              rows.map((row) => (
                <TableRow
                  key={row.id}
                  className={cn("relative h-14 hover:bg-muted/30", rowClassName?.(row.original))}
                >
                  {row.getVisibleCells().map((cell) => {
                    const meta = cell.column.columnDef.meta;
                    return (
                      <TableCell
                        key={cell.id}
                        className={cn(
                          meta?.numeric && "text-right tabular-nums",
                          meta?.wide && "hidden md:table-cell",
                          meta?.first && "pl-5",
                          meta?.last && "pr-5",
                          meta?.cellClassName,
                        )}
                      >
                        {flexRender(cell.column.columnDef.cell, cell.getContext())}
                      </TableCell>
                    );
                  })}
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </div>
      {footer && rowCount > 0 ? (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t px-5 py-2.5 text-[13px] text-muted-foreground">
          <span className="tabular-nums">
            {formatNumber(from)}–{formatNumber(to)} of {formatNumber(rowCount)}
          </span>
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-2">
              <span className="hidden sm:inline">Rows per page</span>
              <Select
                value={String(pageSize)}
                onValueChange={(v) =>
                  onStateChange({ ...state, pagination: { pageIndex: 0, pageSize: Number(v) } })
                }
              >
                <SelectTrigger size="sm" className="h-8 w-[72px]" aria-label="Rows per page">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent align="end">
                  {PAGE_SIZES.map((n) => (
                    <SelectItem key={n} value={String(n)}>
                      {n}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <span className="tabular-nums">
              Page {formatNumber(pageIndex + 1)} of{" "}
              {formatNumber(Math.max(1, table.getPageCount()))}
            </span>
            <div className="flex items-center gap-1">
              <Button
                variant="outline"
                size="icon"
                className="size-8"
                aria-label="Previous page"
                disabled={!table.getCanPreviousPage()}
                onClick={() => table.previousPage()}
              >
                <ChevronLeftIcon />
              </Button>
              <Button
                variant="outline"
                size="icon"
                className="size-8"
                aria-label="Next page"
                disabled={!table.getCanNextPage()}
                onClick={() => table.nextPage()}
              >
                <ChevronRightIcon />
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}

function SearchInput({
  value,
  placeholder,
  onChange,
}: {
  value: string;
  placeholder: string;
  onChange: (value: string) => void;
}) {
  const [draft, setDraft] = useState(value);
  const [synced, setSynced] = useState(value);
  const latest = useRef(onChange);

  if (value !== synced) {
    setSynced(value);
    setDraft(value);
  }

  useEffect(() => {
    latest.current = onChange;
  });

  useEffect(() => {
    if (draft === value) return;
    const timer = window.setTimeout(() => latest.current(draft), 250);
    return () => window.clearTimeout(timer);
  }, [draft, value]);

  return (
    <div className="relative w-full sm:max-w-xs">
      <SearchIcon
        className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        aria-hidden
      />
      <Input
        type="search"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        placeholder={placeholder}
        aria-label={placeholder}
        className="h-8 pl-8"
      />
    </div>
  );
}

export function FilterSelect<V extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: V | "all";
  options: { value: V | "all"; label: string }[];
  onChange: (value: V | "all") => void;
}) {
  return (
    <Select value={value} onValueChange={(v) => onChange(v as V | "all")}>
      <SelectTrigger size="sm" className="h-8 min-w-36" aria-label={label}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent align="end">
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
