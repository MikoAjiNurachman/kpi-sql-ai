SELECT
   date,

    SUM(m.payload) / 1024 AS payload_5g_gb,

    SUM(m.max_rrc_user_number) AS rrc_user_5g,

    GREATEST(
        SUM(m.cell_average_number_of_dl_active_ues),
        SUM(m.cell_average_number_of_ul_active_ues)
    ) AS active_user_5g,

    CASE
        WHEN SUM(m.number_of_sn_add_requests) = 0 THEN NULL
        WHEN (
            SUM(m.num_sn_setup_success_rate)
            / SUM(m.number_of_sn_add_requests)
        ) * 100 > 100 THEN 100
        ELSE (
            SUM(m.num_sn_setup_success_rate)
            / SUM(m.number_of_sn_add_requests)
        ) * 100
    END AS sn_setup_sr_5g,

    CASE
        WHEN SUM(m.denum_nr_retainability) = 0 THEN NULL
        WHEN (
            SUM(m.num_nr_retainability)
            / SUM(m.denum_nr_retainability)
        ) * 100 < 0 THEN 0
        ELSE (
            SUM(m.num_nr_retainability)
            / SUM(m.denum_nr_retainability)
        ) * 100
    END AS nr_drop_rate,

    CASE
        WHEN SUM(m.denum_intra_handover_success_rate) = 0 THEN NULL
        WHEN (
            SUM(m.num_intra_handover_success_rate)
            / SUM(m.denum_intra_handover_success_rate)
        ) * 100 > 100 THEN 100
        ELSE (
            SUM(m.num_intra_handover_success_rate)
            / SUM(m.denum_intra_handover_success_rate)
        ) * 100
    END AS intra_ho_sr_5g,

    CASE
        WHEN SUM(m.denum_inter_handover_success_rate) = 0 THEN NULL
        WHEN (
            SUM(m.num_inter_handover_success_rate)
            / SUM(m.denum_inter_handover_success_rate)
        ) * 100 > 100 THEN 100
        ELSE (
            SUM(m.num_inter_handover_success_rate)
            / SUM(m.denum_inter_handover_success_rate)
        ) * 100
    END AS inter_ho_sr_5g,

    AVG(m.user_throughput_dl) AS dl_user_thp_5g,

    AVG(m.user_throughput_ul) AS ul_user_thp_5g,

    CASE
        WHEN SUM(m.denum_prb_utilization_dl) = 0 THEN NULL
        ELSE (
            SUM(m.num_prb_utilization_dl)
            / SUM(m.denum_prb_utilization_dl)
        ) * 100
    END AS dl_prb_util_5g,

    CASE
        WHEN SUM(m.denum_prb_utilization_ul) = 0 THEN NULL
        ELSE (
            SUM(m.num_prb_utilization_ul)
            / SUM(m.denum_prb_utilization_ul)
        ) * 100
    END AS ul_prb_util_5g,

    CASE
        WHEN SUM(m.denum_average_cqi) = 0 THEN NULL
        ELSE
            SUM(m.num_average_cqi)
            / SUM(m.denum_average_cqi)
    END AS average_cqi_5g,

    CASE
        WHEN SUM(m.denum_latency_dl) = 0 THEN NULL
        ELSE
            SUM(m.num_latency_dl)
            / SUM(m.denum_latency_dl)
    END AS dl_latency_5g,

    CASE
        WHEN SUM(m.denum_latency_ul) = 0 THEN NULL
        ELSE
            SUM(m.num_latency_ul)
            / SUM(m.denum_latency_ul)
    END AS ul_latency_5g,

    CASE
        WHEN SUM(m.denum_packet_loss) = 0 THEN NULL
        ELSE (
            SUM(m.num_packet_loss)
            / SUM(m.denum_packet_loss)
        ) * 100
    END AS packet_loss_5g,

    CASE
        WHEN SUM(m.denum_spectrum_eff) = 0 THEN NULL
        ELSE
            SUM(m.num_spectrum_eff)
            / SUM(m.denum_spectrum_eff)
    END AS se_5g,

    AVG(m.avg_uplink_interference) AS ul_interference,

    ndp(
        SUM(m.cell_availability_rate_num),
        COUNT(*) * 60 * 60
    ) AS avail_5g,

    AVG(m.data_integrity) AS integrity_5g,

    SUM(m.payload_dl) / 1024 AS payload_5g_gb_dl,

    SUM(m.payload_ul) / 1024 AS payload_5g_gb_ul

FROM meas_5g_daily AS m

JOIN network_cell AS n
    ON n.id = m.network_cell_id

WHERE n.site_id IN ('JAP016')
  AND m.date BETWEEN DATE '2026-01-01' AND DATE '2026-01-30'