select m.date as date
, n.region
, '2G' as tech
, sum(payload_mbyte) as payload

from public.meas_2g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by m.date
, n.region

union all

select m.date as date
, n.region
, '4G' as tech
, sum(payload_mbyte) as payload

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by m.date
, n.region

union all

select m.date as date
, n.region
, '5G' as tech
, sum(payload) as payload

from public.meas_5g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by m.date
, n.region

order by date, region, tech
limit 5000
