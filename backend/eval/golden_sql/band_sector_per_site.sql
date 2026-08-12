select m.date as date
, n.site_id
, n.band
, n.sector
, nds(sum(cell_availability_num), sum(cell_availability_denum)) as cell_availability
, sum(payload_mbyte) as payload_mbyte

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2
and n.region = $3

group by m.date
, n.site_id
, n.band
, n.sector

order by date, n.site_id, n.band, n.sector
limit 5000
