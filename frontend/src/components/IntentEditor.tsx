"use client";

import { useState, useMemo, useEffect, useLayoutEffect, useRef } from "react";
import type { QueryIntent, Filter as FilterType, OrderSpec, CatalogData, MetricInfo } from "@/lib/types";
import { X, Plus, ChevronDown, Hash, ListFilter, ArrowUpDown } from "lucide-react";

interface IntentEditorProps {
  intent: QueryIntent;
  onChange: (intent: QueryIntent) => void;
  catalog: CatalogData | null;
}

/** Satu baris di dropdown. `group` jadi judul pemisah, `hint` teks abu-abu. */
type PickerEntry = [
  string,
  { id?: string; label?: string; aliases?: string[]; group?: string; hint?: string },
];

const TECH_LABEL: Record<string, string> = {
  meas_4g_daily: "4G / LTE",
  meas_2g_daily: "2G / GSM",
  meas_5g_daily: "5G / NR",
};

// 4G duluan: metric incumbent dan yang paling sering dipakai.
const TECH_ORDER = ["meas_4g_daily", "meas_2g_daily", "meas_5g_daily"];

function techRank(table?: string): number {
  const i = TECH_ORDER.indexOf(table ?? "");
  return i < 0 ? 99 : i;
}

export function IntentEditor({ intent: rawIntent, onChange, catalog }: IntentEditorProps) {
  /**
   * Field array dipastikan benar-benar array sebelum dipakai.
   *
   * Slice nil di Go menjadi `null` di JSON, bukan `[]`. `filters` dan
   * `order_by` tidak wajib ada di JSON Schema planner, jadi model boleh
   * menghilangkannya — dan komponen ini dulu mati seketika dengan
   * "Cannot read properties of null (reading 'length')".
   *
   * Backend sudah menormalkan di batas keluarannya, tapi jaring ini tetap ada:
   * /render dan /execute menerima intent dari klien mana pun, dan editor tidak
   * boleh menjatuhkan seluruh halaman gara-gara satu field null.
   */
  const intent = useMemo<QueryIntent>(
    () => ({
      ...rawIntent,
      metrics: rawIntent.metrics ?? [],
      dimensions: rawIntent.dimensions ?? [],
      filters: rawIntent.filters ?? [],
    }),
    [rawIntent]
  );

  const [showMetricPicker, setShowMetricPicker] = useState(false);
  const [showDimPicker, setShowDimPicker] = useState(false);
  const [showFilterPicker, setShowFilterPicker] = useState(false);
  const [showOrderPicker, setShowOrderPicker] = useState(false);

  // Filter metrics by search term
  const [metricSearch, setMetricSearch] = useState("");
  const [dimSearch, setDimSearch] = useState("");
  const [filterSearch, setFilterSearch] = useState("");

  // Urut: teknologi -> kategori -> label. Daftar datar 55 metric tidak bisa
  // dipakai; user melaporkan "Average CQI" dan "Average CQI (5G)" berjejer
  // tanpa pemisah.
  const metricEntries = useMemo<PickerEntry[]>(() => {
    const raw = Object.entries(catalog?.metrics ?? {}) as [string, MetricInfo][];
    raw.sort((a, b) => {
      const t = techRank(a[1].table) - techRank(b[1].table);
      if (t !== 0) return t;
      const c = (a[1].category ?? "").localeCompare(b[1].category ?? "");
      if (c !== 0) return c;
      return (a[1].label ?? a[0]).localeCompare(b[1].label ?? b[0]);
    });
    return raw.map(([id, m]): PickerEntry => [
      id,
      {
        id,
        label: m.label,
        aliases: m.aliases,
        group: TECH_LABEL[m.table ?? ""] ?? "Lainnya",
        hint: [m.category, m.unit].filter(Boolean).join(" · "),
      },
    ]);
  }, [catalog?.metrics]);
  // Dimensi selectable_only DIBUANG di sini, bukan cuma disembunyikan visual:
  // backend menolak intent yang memakainya sebagai grouping utama, jadi
  // menampilkannya di picker berarti menawarkan pilihan yang pasti gagal.
  // (`cell_name` ikut otomatis sebagai companion `cell` — tidak hilang.)
  //
  // Urut level besar -> kecil: region, site, cell, lalu dimensi atribut
  // (level 0: band, sector, vendor).
  const dimEntries = useMemo(
    () =>
      Object.entries(catalog?.dimensions ?? {})
        .filter(([, d]) => !d.selectable_only)
        .sort((a, b) => (b[1].level ?? 99) - (a[1].level ?? 99)),
    [catalog?.dimensions]
  );
  const filterEntries = useMemo(
    () => Object.entries(catalog?.filters ?? {}),
    [catalog?.filters]
  );

  // --- Metrics ---
  const filteredMetrics = useMemo(() => {
    if (!metricSearch) return metricEntries;
    const q = metricSearch.toLowerCase();
    return metricEntries.filter(
      ([id, m]) =>
        id.toLowerCase().includes(q) ||
        m.label?.toLowerCase().includes(q) ||
        (m.aliases ?? []).some((a) => a.toLowerCase().includes(q))
    );
  }, [metricEntries, metricSearch]);

  const addMetric = (id: string) => {
    if (!intent.metrics.includes(id)) {
      onChange({ ...intent, metrics: [...intent.metrics, id] });
    }
    setShowMetricPicker(false);
    setMetricSearch("");
  };

  const removeMetric = (id: string) => {
    onChange({ ...intent, metrics: intent.metrics.filter((m) => m !== id) });
  };

  // --- Dimensions ---
  const filteredDims = useMemo(() => {
    if (!dimSearch) return dimEntries;
    const q = dimSearch.toLowerCase();
    return dimEntries.filter(
      ([id, d]) =>
        id.toLowerCase().includes(q) ||
        d.label?.toLowerCase().includes(q) ||
        (d.aliases ?? []).some((a) => a.toLowerCase().includes(q))
    );
  }, [dimEntries, dimSearch]);

  const addDim = (id: string) => {
    if (!intent.dimensions.includes(id)) {
      onChange({ ...intent, dimensions: [...intent.dimensions, id] });
    }
    setShowDimPicker(false);
    setDimSearch("");
  };

  const removeDim = (id: string) => {
    onChange({ ...intent, dimensions: intent.dimensions.filter((d) => d !== id) });
  };

  // --- Filters ---
  const filteredFilters = useMemo(() => {
    if (!filterSearch) return filterEntries;
    const q = filterSearch.toLowerCase();
    return filterEntries.filter(
      ([id, f]) =>
        id.toLowerCase().includes(q) ||
        f.label?.toLowerCase().includes(q) ||
        (f.aliases ?? []).some((a) => a.toLowerCase().includes(q))
    );
  }, [filterEntries, filterSearch]);

  const addFilter = (fieldId: string) => {
    const newFilter: FilterType = { field: fieldId, operator: "eq", values: [""] };
    onChange({ ...intent, filters: [...intent.filters, newFilter] });
    setShowFilterPicker(false);
    setFilterSearch("");
  };

  const removeFilter = (index: number) => {
    const newFilters = [...intent.filters];
    newFilters.splice(index, 1);
    onChange({ ...intent, filters: newFilters });
  };

  const updateFilter = (index: number, patch: Partial<FilterType>) => {
    const newFilters = [...intent.filters];
    newFilters[index] = { ...newFilters[index], ...patch };
    onChange({ ...intent, filters: newFilters });
  };

  // --- Order By ---
  const addOrderBy = (field: string) => {
    const existing = intent.order_by?.find((o) => o.field === field);
    if (!existing) {
      const spec: OrderSpec = { field, dir: "desc" };
      const newOrder = [...(intent.order_by ?? []), spec];
      onChange({ ...intent, order_by: newOrder });
    }
    setShowOrderPicker(false);
  };

  const removeOrderBy = (index: number) => {
    const newOrder = [...(intent.order_by ?? [])];
    newOrder.splice(index, 1);
    onChange({ ...intent, order_by: newOrder.length ? newOrder : undefined });
  };

  const toggleDir = (field: string) => {
    const newOrder = intent.order_by?.map((o) =>
      o.field === field ? { ...o, dir: (o.dir === "asc" ? "desc" : "asc") as "asc" | "desc" } : o
    );
    onChange({ ...intent, order_by: newOrder });
  };

  // --- Table variant & time grain ---
  //
  // Varian dan grain SALING TERIKAT, dan itu berasal dari catalog:
  // tabel hourly mendeklarasikan grains [hour, day], tabel daily &
  // bh_activeuser [day, week, month] (backend/catalog/tables.yaml).
  //
  // Pasangan yang tidak cocok ditolak backend lewat ValidateIntent, jadi
  // kalau editor mengizinkannya user baru tahu setelah query gagal. Lebih
  // baik pilihannya memang tidak ada.
  const VARIANT_GRAINS = {
    daily: ["day", "week", "month"],
    hourly: ["hour", "day"],
    bh_activeuser: ["day", "week", "month"],
  } as const;

  const variant = intent.table_variant ?? "daily";
  const grainOptions: readonly QueryIntent["time_grain"][] = VARIANT_GRAINS[variant];

  const updateTimeGrain = (grain: QueryIntent["time_grain"]) => {
    onChange({ ...intent, time_grain: grain });
  };

  // Mengganti varian ikut membetulkan grain yang jadi tidak sah. Tanpa ini,
  // pindah dari Hourly (grain "hour") ke Harian menghasilkan intent yang
  // ditolak backend, dan pesannya muncul jauh dari tempat user menekan.
  const updateVariant = (v: "daily" | "hourly" | "bh_activeuser") => {
    const allowed: readonly QueryIntent["time_grain"][] = VARIANT_GRAINS[v];
    const grain = allowed.includes(intent.time_grain) ? intent.time_grain : allowed[0];
    onChange({ ...intent, table_variant: v, time_grain: grain });
  };

  const updateDate = (field: "date_from" | "date_to", value: string) => {
    onChange({ ...intent, [field]: value });
  };

  // --- Limit ---
  const updateLimit = (value: string) => {
    const num = parseInt(value, 10);
    if (!isNaN(num) && num > 0) {
      onChange({ ...intent, limit: num });
    } else if (value === "") {
      const newIntent = { ...intent };
      delete newIntent.limit;
      onChange(newIntent);
    }
  };

  // --- Chip rendering helpers ---
  const metricLabel = (id: string) => catalog?.metrics[id]?.label ?? id;
  const dimLabel = (id: string) => catalog?.dimensions[id]?.label ?? id;
  const filterLabel = (f: FilterType) => {
    const catFilter = catalog?.filters[f.field];
    return `${catFilter?.label ?? f.field} ${f.operator === "eq" ? "=" : f.operator === "in" ? "IN" : f.operator === "not_in" ? "NOT IN" : "LIKE"} ${f.values.filter(Boolean).join(", ")}`;
  };

  const GRAIN_LABEL: Record<QueryIntent["time_grain"], string> = {
    hour: "Hourly",
    day: "Daily",
    week: "Weekly",
    month: "Monthly",
  };

  const VARIANT_LABEL: Record<"daily" | "hourly" | "bh_activeuser", string> = {
    daily: "Harian",
    hourly: "Per jam",
    bh_activeuser: "Busy hour",
  };

  return (
    <div className="space-y-4">
      {/* Metrics */}
      <section className="relative">
        <div className="flex items-center gap-1.5 text-sm font-medium mb-1.5">
          <Hash className="w-3.5 h-3.5 text-muted-foreground" />
          Metrics
        </div>
        <div className="flex flex-wrap gap-1.5 min-h-[32px] items-center rounded-lg border border-input px-2 py-1 bg-background">
          {intent.metrics.map((id) => (
            <span
              key={id}
              className="inline-flex items-center gap-1 px-2 py-0.5 text-xs font-medium rounded-md bg-primary/10 text-primary"
            >
              {metricLabel(id)}
              <button onClick={() => removeMetric(id)} className="hover:text-destructive transition-colors">
                <X className="w-3 h-3" />
              </button>
            </span>
          ))}
          <button
            onClick={() => setShowMetricPicker(!showMetricPicker)}
            className="inline-flex items-center gap-1 px-2 py-0.5 text-xs rounded-md border border-input hover:bg-muted transition-colors"
          >
            <Plus className="w-3 h-3" /> Tambah
          </button>
        </div>
        {showMetricPicker && (
          <MetricPicker
            allMetrics={filteredMetrics}
            selectedIds={intent.metrics}
            onSelect={addMetric}
            onClose={() => setShowMetricPicker(false)}
            search={metricSearch}
            onSearchChange={setMetricSearch}
          />
        )}
      </section>

      {/* Dimensions */}
      <section className="relative">
        <div className="flex items-center gap-1.5 text-sm font-medium mb-1.5">
          <ListFilter className="w-3.5 h-3.5 text-muted-foreground" />
          Group by
        </div>
        <div className="flex flex-wrap gap-1.5 min-h-[32px] items-center rounded-lg border border-input px-2 py-1 bg-background">
          {intent.dimensions.map((id) => (
            <span
              key={id}
              className="inline-flex items-center gap-1 px-2 py-0.5 text-xs font-medium rounded-md bg-secondary text-secondary-foreground"
            >
              {dimLabel(id)}
              <button onClick={() => removeDim(id)} className="hover:text-destructive transition-colors">
                <X className="w-3 h-3" />
              </button>
            </span>
          ))}
          <button
            onClick={() => setShowDimPicker(!showDimPicker)}
            className="inline-flex items-center gap-1 px-2 py-0.5 text-xs rounded-md border border-input hover:bg-muted transition-colors"
          >
            <Plus className="w-3 h-3" /> Tambah
          </button>
        </div>
        {showDimPicker && (
          <MetricPicker
            allMetrics={filteredDims.map(([id, d]) => [id, { id, label: d.label, aliases: d.aliases }])}
            selectedIds={intent.dimensions}
            onSelect={addDim}
            onClose={() => setShowDimPicker(false)}
            search={dimSearch}
            onSearchChange={setDimSearch}
          />
        )}
      </section>

      {/* Sumber data (varian tabel) */}
      <section>
        <label className="block text-sm font-medium mb-1.5">Sumber data</label>
        <div className="relative inline-flex items-center">
          <select
            value={variant}
            onChange={(e) =>
              updateVariant(e.target.value as "daily" | "hourly" | "bh_activeuser")
            }
            className="appearance-none rounded-lg border border-input bg-background px-3 py-2 pr-8 text-sm focus:outline-none focus:ring-2 focus:ring-primary/50 cursor-pointer"
          >
            <option value="daily">{VARIANT_LABEL.daily}</option>
            <option value="hourly">{VARIANT_LABEL.hourly}</option>
            <option value="bh_activeuser">{VARIANT_LABEL.bh_activeuser}</option>
          </select>
          <ChevronDown className="w-3.5 h-3.5 text-muted-foreground absolute right-2 pointer-events-none" />
        </div>
        {variant === "bh_activeuser" && (
          <p className="mt-1.5 text-xs text-muted-foreground">
            Busy hour hanya tersedia untuk 4G dan 5G. Satu baris per cell per hari,
            yaitu jam sibuknya — jadi periodenya tetap harian.
          </p>
        )}
        {variant === "hourly" && (
          <p className="mt-1.5 text-xs text-muted-foreground">
            Data per jam jauh lebih besar. Rentang tanggalnya dibatasi 2 hari untuk
            periode Hourly, 7 hari untuk Daily.
          </p>
        )}
      </section>

      {/* Time grain */}
      <section>
        <label className="block text-sm font-medium mb-1.5">Periode</label>
        <div className="relative inline-flex items-center">
          <select
            value={intent.time_grain}
            onChange={(e) => updateTimeGrain(e.target.value as QueryIntent["time_grain"])}
            className="appearance-none rounded-lg border border-input bg-background px-3 py-2 pr-8 text-sm focus:outline-none focus:ring-2 focus:ring-primary/50 cursor-pointer"
          >
            {grainOptions.map((g) => (
              <option key={g} value={g}>
                {GRAIN_LABEL[g]}
              </option>
            ))}
          </select>
          <ChevronDown className="w-3.5 h-3.5 text-muted-foreground absolute right-2 pointer-events-none" />
        </div>
      </section>

      {/* Date range */}
      <section>
        <label className="block text-sm font-medium mb-1.5">Tanggal</label>
        <div className="flex gap-2 items-center">
          <input
            type="date"
            value={intent.date_from}
            onChange={(e) => updateDate("date_from", e.target.value)}
            className="rounded-lg border border-input bg-background px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-primary/50 w-full"
          />
          <span className="text-muted-foreground">→</span>
          <input
            type="date"
            value={intent.date_to}
            onChange={(e) => updateDate("date_to", e.target.value)}
            className="rounded-lg border border-input bg-background px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-primary/50 w-full"
          />
        </div>
      </section>

      {/* Filters */}
      <section className="relative">
        <div className="flex items-center justify-between mb-1.5">
          <span className="text-sm font-medium flex items-center gap-1.5">
            <ListFilter className="w-3.5 h-3.5 text-muted-foreground" />
            Filter
          </span>
          <button
            onClick={() => setShowFilterPicker(!showFilterPicker)}
            className="inline-flex items-center gap-1 px-2 py-0.5 text-xs rounded-md border border-input hover:bg-muted transition-colors"
          >
            <Plus className="w-3 h-3" /> Tambah Filter
          </button>
        </div>
        {intent.filters.length === 0 && (
          <p className="text-xs text-muted-foreground italic">Tidak ada filter</p>
        )}
        <div className="space-y-1.5">
          {intent.filters.map((f, idx) => (
            <FilterRow
              key={`${f.field}-${idx}`}
              filter={f}
              catalog={catalog}
              onChange={(patch) => updateFilter(idx, patch)}
              onRemove={() => removeFilter(idx)}
            />
          ))}
        </div>
        {showFilterPicker && (
          <MetricPicker
            allMetrics={filteredFilters.map(([id, f]) => [id, { id, label: f.label, aliases: f.aliases }])}
            selectedIds={intent.filters.map((f) => f.field)}
            onSelect={addFilter}
            onClose={() => setShowFilterPicker(false)}
            search={filterSearch}
            onSearchChange={setFilterSearch}
          />
        )}
      </section>

      {/* Order by */}
      <section className="relative">
        <div className="flex items-center justify-between mb-1.5">
          <span className="text-sm font-medium flex items-center gap-1.5">
            <ArrowUpDown className="w-3.5 h-3.5 text-muted-foreground" />
            Order by
          </span>
          <button
            onClick={() => setShowOrderPicker(!showOrderPicker)}
            className="inline-flex items-center gap-1 px-2 py-0.5 text-xs rounded-md border border-input hover:bg-muted transition-colors"
          >
            <Plus className="w-3 h-3" /> Tambah Sort
          </button>
        </div>
        {intent.order_by && intent.order_by.length > 0 ? (
          <div className="space-y-1.5">
            {intent.order_by.map((o, idx) => (
              <div key={o.field} className="flex items-center gap-2 text-sm rounded-md border border-input px-2 py-1 bg-background">
                {/* order_by boleh menunjuk metric ATAU dimensi. Mencari di
                    catalog.metrics saja membuat sort per dimensi tampil sebagai
                    ID mentah ("site") alih-alih labelnya ("Site"). */}
                <span className="font-medium">
                  {catalog?.metrics[o.field]?.label ??
                    catalog?.dimensions[o.field]?.label ??
                    o.field}
                </span>
                <button onClick={() => toggleDir(o.field)} className="text-muted-foreground hover:text-primary transition-colors">
                  {o.dir === "asc" ? "↑ Asc" : "↓ Desc"}
                </button>
                <button onClick={() => removeOrderBy(idx)} className="ml-auto text-muted-foreground hover:text-destructive transition-colors">
                  <X className="w-3 h-3" />
                </button>
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-muted-foreground italic">Tidak ada sort</p>
        )}
        {showOrderPicker && (
          <MetricPicker
            // Dimensi WAJIB dikasih group sendiri. metricEntries membawa judul
            // teknologi, dan tanpa judul di sini dimensi menempel persis di
            // bawah judul "5G / NR" — terbaca seolah `region` dan `site` itu
            // metric 5G.
            allMetrics={[
              ...metricEntries,
              ...dimEntries.map(([id, d]): PickerEntry => [
                id,
                { id, label: d.label, aliases: d.aliases, group: "Dimensi" },
              ]),
            ]}
            selectedIds={intent.order_by?.map((o) => o.field) ?? []}
            onSelect={addOrderBy}
            onClose={() => setShowOrderPicker(false)}
          />
        )}
      </section>

      {/* Limit */}
      <section>
        <label className="block text-sm font-medium mb-1.5">Limit (baris)</label>
        <input
          type="number"
          min={1}
          value={intent.limit ?? ""}
          onChange={(e) => updateLimit(e.target.value)}
          placeholder="Kosongkan untuk default"
          className="rounded-lg border border-input bg-background px-3 py-2 text-sm w-40 focus:outline-none focus:ring-2 focus:ring-primary/50"
        />
      </section>
    </div>
  );
}

// --- Sub-components ---

function MetricPicker({
  allMetrics,
  selectedIds,
  onSelect,
  onClose,
  search = "",
  onSearchChange,
}: {
  allMetrics: PickerEntry[];
  selectedIds: string[];
  onSelect: (id: string) => void;
  onClose: () => void;
  search?: string;
  onSearchChange?: (v: string) => void;
}) {
  const ref = useRef<HTMLDivElement>(null);

  // Buka ke ATAS kalau ruang di bawah tidak cukup.
  //
  // Editor intent berada di bawah panel SQL yang panjang, dan komposer
  // menempel di dasar layar — picker paling bawah (Filter, Order by) hampir
  // selalu kehabisan ruang dan tertutup komposer kalau selalu membuka ke bawah.
  const [dropUp, setDropUp] = useState(false);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const r = el.getBoundingClientRect();
    const trigger = el.parentElement?.getBoundingClientRect();
    const ruangBawah = window.innerHeight - r.top;
    const ruangAtas = trigger ? trigger.top : r.top;
    // Hanya balik arah kalau di atas memang lebih lega — kalau dua-duanya
    // sempit, tetap ke bawah supaya perilakunya bisa ditebak.
    setDropUp(ruangBawah < r.height + 16 && ruangAtas > ruangBawah);
  }, []);

  useEffect(() => {
    const handler = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose();
    };
    const onEsc = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    document.addEventListener("mousedown", handler);
    document.addEventListener("keydown", onEsc);
    return () => {
      document.removeEventListener("mousedown", handler);
      document.removeEventListener("keydown", onEsc);
    };
  }, [onClose]);

  const filtered = useMemo(() => {
    if (!search) return allMetrics;
    const q = search.toLowerCase();
    return allMetrics.filter(
      ([id, m]) => id.toLowerCase().includes(q) || m.label?.toLowerCase().includes(q) || (m.aliases ?? []).some((a) => a.toLowerCase().includes(q))
    );
  }, [allMetrics, search]);

  return (
    // `left-0` + `top-full`/`bottom-full` WAJIB eksplisit. Sebelumnya cuma
    // `absolute` tanpa offset sama sekali, dan tidak ada satu pun ancestor yang
    // positioned — jadi containing block-nya melompat ke blok awal dokumen dan
    // dropdown muncul jauh di bawah layar, bukan di bawah tombol yang diklik.
    <div
      ref={ref}
      className={`absolute left-0 z-50 max-h-64 w-72 overflow-auto rounded-lg border border-input bg-background shadow-lg ${
        dropUp ? "bottom-full mb-1" : "top-full mt-1"
      }`}
    >
      {onSearchChange && (
        <input
          type="text"
          value={search}
          onChange={(e) => onSearchChange(e.target.value)}
          placeholder="Cari..."
          className="w-full px-3 py-2 text-sm border-b border-input focus:outline-none rounded-t-lg"
          autoFocus
        />
      )}
      {filtered.length === 0 ? (
        <p className="px-3 py-4 text-xs text-muted-foreground">Tidak ditemukan</p>
      ) : (
        filtered.map(([id, m], idx) => {
          // Judul dicetak saat grup BERUBAH dari baris sebelumnya. Daftarnya
          // sudah terurut per teknologi, jadi satu judul per teknologi.
          const grupSebelumnya = idx > 0 ? filtered[idx - 1][1].group : undefined;
          const tampilkanJudul = Boolean(m.group) && m.group !== grupSebelumnya;
          return (
            <div key={id}>
              {tampilkanJudul && (
                <div className="sticky top-0 z-10 border-y border-input bg-muted px-3 py-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                  {m.group}
                </div>
              )}
              <button
                onClick={() => onSelect(id)}
                disabled={selectedIds.includes(id)}
                className={`w-full text-left px-3 py-2 text-sm transition-colors ${
                  selectedIds.includes(id)
                    ? "text-muted-foreground bg-muted/50 cursor-default"
                    : "hover:bg-accent hover:text-accent-foreground"
                }`}
              >
                <span className="font-medium">{m.label ?? id}</span>
                {m.hint && (
                  <span className="ml-2 text-xs text-muted-foreground">{m.hint}</span>
                )}
                {selectedIds.includes(id) && (
                  <span className="ml-2 text-xs text-muted-foreground">(sudah dipilih)</span>
                )}
              </button>
            </div>
          );
        })
      )}
    </div>
  );
}

function FilterRow({
  filter,
  catalog,
  onChange,
  onRemove,
}: {
  filter: FilterType;
  catalog: CatalogData | null;
  onChange: (patch: Partial<FilterType>) => void;
  onRemove: () => void;
}) {
  const catFilter = catalog?.filters[filter.field];

  return (
    <div className="flex items-center gap-2 text-sm rounded-md border border-input px-2 py-1.5 bg-background">
      <span className="font-medium min-w-[80px] truncate" title={catFilter?.label ?? filter.field}>
        {catFilter?.label ?? filter.field}
      </span>

      <select
        value={filter.operator}
        onChange={(e) => onChange({ operator: e.target.value as FilterType["operator"] })}
        className="rounded border border-input bg-background px-1.5 py-0.5 text-xs focus:outline-none cursor-pointer"
      >
        <option value="eq">=</option>
        <option value="in">IN</option>
        <option value="not_in">NOT IN</option>
        <option value="like">LIKE</option>
      </select>

      <input
        type="text"
        value={filter.values.join(", ")}
        onChange={(e) => onChange({ values: e.target.value.split(",").map((v) => v.trim()) })}
        placeholder="nilai..."
        className="flex-1 min-w-[80px] rounded border border-input bg-background px-2 py-0.5 text-xs focus:outline-none"
      />

      <button onClick={onRemove} className="text-muted-foreground hover:text-destructive transition-colors">
        <X className="w-3.5 h-3.5" />
      </button>
    </div>
  );
}
