select date_trunc('month', m.date)::date as period
, n.region
, n.band
, nds(sum(nr_mobility_num), sum(nr_mobility_denum)) as nr_mobility_5g
, sum(nr_mobility_num) as num_nr_mobility_5g
, sum(nr_mobility_denum) as denum_nr_mobility_5g
, nds(sum(num_user_throughput_dl), sum(denum_user_throughput_dl)) as user_dl_throughput_5g
, sum(num_user_throughput_dl) as num_user_dl_throughput_5g
, sum(denum_user_throughput_dl) as denum_user_dl_throughput_5g
, nds(sum(num_prb_utilization_dl), sum(denum_prb_utilization_dl)) as dl_prb_utilization_5g
, sum(num_prb_utilization_dl) as num_dl_prb_utilization_5g
, sum(denum_prb_utilization_dl) as denum_dl_prb_utilization_5g
, sum(payload) as payload_mbyte_5g

from public.meas_5g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by date_trunc('month', m.date)::date
, n.region
, n.band

order by period, n.region, n.band
limit 5000
