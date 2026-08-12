select m.date as date
, n.site_id
, avg(average_cqi) as average_cqi
, avg(user_dl_throughput_kbps) as user_dl_throughput_kbps
, sum(volte_traffic_erl) as traffic_erl

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by m.date
, n.site_id

order by date, n.site_id
limit 5000
