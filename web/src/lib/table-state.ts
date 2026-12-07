import { z } from "zod";
import type { TableState } from "@/components/data-table";

export const listSearchSchema = z.object({
  q: z.string().optional(),
  sort: z.string().optional(),
  order: z.enum(["asc", "desc"]).optional(),
  page: z.number().int().min(1).optional(),
  size: z.number().int().optional(),
});
export type ListSearch = z.infer<typeof listSearchSchema>;

export type ListParams = {
  q?: string;
  sort: string;
  order: "asc" | "desc";
  limit: number;
  offset: number;
};

export function tableState(search: ListSearch, defaultSort: string, defaultSize = 25): TableState {
  return {
    search: search.q ?? "",
    sorting: [{ id: search.sort ?? defaultSort, desc: (search.order ?? "desc") === "desc" }],
    pagination: { pageIndex: (search.page ?? 1) - 1, pageSize: search.size ?? defaultSize },
  };
}

export function listSearch(state: TableState): ListSearch {
  const sort = state.sorting[0];
  return {
    q: state.search || undefined,
    sort: sort?.id,
    order: sort ? (sort.desc ? "desc" : "asc") : undefined,
    page: state.pagination.pageIndex > 0 ? state.pagination.pageIndex + 1 : undefined,
    size: state.pagination.pageSize === 25 ? undefined : state.pagination.pageSize,
  };
}

export function listParams(state: TableState): ListParams {
  const sort = state.sorting[0];
  return {
    q: state.search || undefined,
    sort: sort?.id ?? "",
    order: sort?.desc === false ? "asc" : "desc",
    limit: state.pagination.pageSize,
    offset: state.pagination.pageIndex * state.pagination.pageSize,
  };
}
