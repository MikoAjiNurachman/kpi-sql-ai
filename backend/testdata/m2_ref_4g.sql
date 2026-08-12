
select m.date
, n.site_id
, n.cell
, n.cell_name

, nds(sum(num_rrc_setup_sr), sum(denum_rrc_setup_sr)) as rrc_setup_sr

, nds(sum(num_rrc_setup_sr) * sum(num_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_num),
sum(denum_rrc_setup_sr) * sum(denum_e_rab_setup_sr) * sum(s1_signal_connection_est_sr_denum)) as cssr

, nds(sum(num_e_rab_setup_sr), sum(denum_e_rab_setup_sr)) as e_rab_setup_sr
, nds(sum(num_e_rab_drop_rate_percent), sum(denum_e_rab_drop_rate_percent)) as e_rab_drop_rate
, nds(sum(num_ifho_sr), sum(denum_ifho_sr)) as ifho_sr
, nds(sum(num_csfb_sr), sum(denum_csfb_sr)) as csfb_sr
, sum(dl_traffic_volume_mbyte) as dl_traffic_volume_mbyte
, sum(ul_traffic_volume_mbyte) as ul_traffic_volume_mbyte
, sum(payload_mbyte) as payload_mbyte
, nds(sum(num_dl_prb_utilization_percent), sum(denum_dl_prb_utilization_percent)) as dl_prb_utilization
, nds(sum(cell_availability_num), sum(cell_availability_denum)) as cell_availability
, avg(user_dl_throughput_kbps) as user_dl_throughput_kbps
, avg(average_cqi) as average_cqi
, nds(sum(volte_call_drop_rate_num), sum(volte_call_drop_rate_denum)) as call_drop_rate
, sum(volte_traffic_erl) as traffic_erl

from public.meas_4g_daily m
join network_cell n on m.network_cell_id = n.id

where m.date between $1 and $2
and n.site_id in ($3)

group by m.date
, n.site_id
, n.cell
, n.cell_name
order by m.date, n.site_id, n.cell, n.cell_name
