select date_trunc('month', m.date)::date as period
, n.region
, nds(sum(num_rrc_setup_sr) * sum(num_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_num), sum(denum_rrc_setup_sr) * sum(denum_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_denum)) as cssr
, sum(num_rrc_setup_sr) * sum(num_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_num) as num_cssr
, sum(denum_rrc_setup_sr) * sum(denum_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_denum) as denum_cssr
, nds(sum(num_e_rab_drop_rate_percent), sum(denum_e_rab_drop_rate_percent)) as e_rab_drop_rate
, sum(num_e_rab_drop_rate_percent) as num_e_rab_drop_rate
, sum(denum_e_rab_drop_rate_percent) as denum_e_rab_drop_rate

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2

group by date_trunc('month', m.date)::date
, n.region

order by cssr asc
limit 20
