select m.date as date
, n.cell
, n.site_id
, n.cell_name
, nds(sum(num_rrc_setup_sr), sum(denum_rrc_setup_sr)) as rrc_setup_sr
, sum(num_rrc_setup_sr) as num_rrc_setup_sr
, sum(denum_rrc_setup_sr) as denum_rrc_setup_sr

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2
and n.site_id = any(ARRAY[$3, $4])

group by m.date
, n.cell
, n.site_id
, n.cell_name

order by date, n.cell, n.site_id, n.cell_name
limit 5000
