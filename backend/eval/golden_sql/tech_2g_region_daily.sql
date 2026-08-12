select m.date as date
, n.region
, nds(sum(num_tch_availability), sum(denum_tch_availability)) as tch_availability_2g
, sum(num_tch_availability) as num_tch_availability_2g
, sum(denum_tch_availability) as denum_tch_availability_2g
, nds(sum(num_tch_drop), sum(denum_tch_drop)) as tch_drop_rate_2g
, sum(num_tch_drop) as num_tch_drop_rate_2g
, sum(denum_tch_drop) as denum_tch_drop_rate_2g
, nds(sum(num_tch_block), sum(denum_tch_blok)) as tch_blocking_2g
, sum(num_tch_block) as num_tch_blocking_2g
, sum(denum_tch_blok) as denum_tch_blocking_2g
, sum(tch_traffic_erlang) as tch_traffic_erl_2g

from public.meas_2g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by m.date
, n.region

order by date, n.region
limit 5000
