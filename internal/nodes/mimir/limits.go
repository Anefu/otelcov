package mimir

// Every per-tenant limit of Mimir 3.0 and 3.2, the tested range, classified
// by what it can do to coverage (decision 74). TestEveryLimitIsClassified
// checks the classification against the limits each version lists
// (testdata/limits-*.txt, from Mimir's own /config output).

// modelledLimits are the limits Limits reads; otelcov models them.
var modelledLimits = map[string]bool{
	"promote_otel_resource_attributes":              true,
	"otel_metric_suffixes_enabled":                  true,
	"otel_keep_identifying_resource_attributes":     true,
	"otel_label_name_underscore_sanitization":       true,
	"otel_label_name_preserve_multiple_underscores": true,
	"max_label_names_per_series":                    true,
	"max_label_names_per_info_series":               true,
	"max_label_name_length":                         true,
	"max_label_value_length":                        true,
	"label_value_length_over_limit_strategy":        true,
}

// unmodelledLimit changes what Mimir stores, or how its rules run, and
// otelcov doesn't model it: unless it has Mimir's default, answers that go
// through the backend are unverified.
type unmodelledLimit struct {
	// def is Mimir's default (the same in 3.0 and 3.2), as YAML decodes it;
	// nil for an empty list or map.
	def any
	// what it does, for the unverified reason.
	what string
	// otlp says it only changes what Mimir stores from OTLP, not from remote
	// write (decision 75).
	otlp bool
}

var unmodelledLimits = map[string]unmodelledLimit{
	"accept_ha_samples":                             {false, "deduplicates HA replicas and removes their replica label", false},
	"drop_labels":                                   {nil, "removes labels before storing", false},
	"metric_relabel_configs":                        {nil, "relabels series before storing", false},
	"name_validation_scheme":                        {"legacy", "changes which names are valid and how OTLP names are translated", false},
	"native_histograms_ingestion_enabled":           {true, "when off, native histogram samples aren't stored", false},
	"max_native_histogram_buckets":                  {0.0, "reduces or refuses native histograms with more buckets", false},
	"otel_convert_histograms_to_nhcb":               {false, "stores OTLP histograms as native histograms with custom buckets", true},
	"otel_created_timestamp_zero_ingestion_enabled": {false, "adds zero samples at OTLP start times", true},
	"otel_native_delta_ingestion":                   {false, "stores delta metrics instead of refusing them", true},
	"otel_promote_scope_metadata":                   {false, "adds otel_scope_* labels", true},
	"otel_translation_strategy":                     {"", "changes how OTLP metric and label names are translated", true},
	"enable_delayed_name_removal":                   {false, "changes when PromQL removes metric names, in rules too", false},
	"enabled_promql_experimental_functions":         {"", "lets rules use experimental PromQL functions", false},
	"enabled_promql_extended_range_selectors":       {"", "lets rules use extended range selectors", false},
	"prom2_range_compat":                            {false, "changes which samples range selectors include, in rules too", false},
	"ruler_recording_rules_evaluation_enabled":      {true, "when off, recording rules don't run", false},
	"ruler_alerting_rules_evaluation_enabled":       {true, "when off, alerting rules don't run", false},
}

// assumedLimits only take effect under load, with late, early or
// out-of-order samples, or with rules and queries larger than a replay's:
// answers assume the tenant stays within them, and reports say so.
var assumedLimits = map[string]bool{
	"ingestion_rate":                                       true,
	"ingestion_burst_size":                                 true,
	"ingestion_burst_factor":                               true,
	"request_rate":                                         true,
	"request_burst_size":                                   true,
	"max_global_series_per_user":                           true,
	"max_global_series_per_metric":                         true,
	"max_active_series_per_user":                           true,
	"creation_grace_period":                                true,
	"past_grace_period":                                    true,
	"out_of_order_time_window":                             true,
	"enforce_out_of_order_window_on_distributor":           true,
	"max_fetched_series_per_query":                         true,
	"max_fetched_chunks_per_query":                         true,
	"max_fetched_chunk_bytes_per_query":                    true,
	"max_estimated_fetched_chunks_per_query_multiplier":    true,
	"max_estimated_memory_consumption_per_query":           true,
	"max_query_lookback":                                   true,
	"max_total_query_length":                               true,
	"max_partial_query_length":                             true,
	"max_query_expression_size_bytes":                      true,
	"ruler_evaluation_delay_duration":                      true,
	"ruler_max_rule_evaluation_results":                    true,
	"ruler_max_rule_groups_per_tenant":                     true,
	"ruler_max_rule_groups_per_tenant_by_namespace":        true,
	"ruler_max_rules_per_rule_group":                       true,
	"ruler_max_rules_per_rule_group_by_namespace":          true,
	"alertmanager_max_alerts_count":                        true,
	"alertmanager_max_alerts_size_bytes":                   true,
	"alertmanager_max_dispatcher_aggregation_groups":       true,
	"alertmanager_notification_rate_limit":                 true,
	"alertmanager_notification_rate_limit_per_integration": true,
}

// ignoredLimits can't change what's stored from OTLP or how rules run:
// query-side caching, sharding and API limits, the compactor, storage
// encryption, usage tracking, exemplars and metadata, HA tracker settings
// (accept_ha_samples turns it on), and Mimir's Alertmanager's configuration
// and delivery.
var ignoredLimits = map[string]bool{
	"active_series_additional_custom_trackers":                                   true,
	"active_series_custom_trackers":                                              true,
	"active_series_limit_response_code":                                          true,
	"active_series_results_max_size_bytes":                                       true,
	"alertmanager_max_config_size_bytes":                                         true,
	"alertmanager_max_grafana_config_size_bytes":                                 true,
	"alertmanager_max_grafana_state_size_bytes":                                  true,
	"alertmanager_max_silence_size_bytes":                                        true,
	"alertmanager_max_silences_count":                                            true,
	"alertmanager_max_template_size_bytes":                                       true,
	"alertmanager_max_templates_count":                                           true,
	"alertmanager_notify_hook_receivers":                                         true,
	"alertmanager_notify_hook_timeout":                                           true,
	"alertmanager_notify_hook_url":                                               true,
	"alertmanager_receivers_firewall_block_cidr_networks":                        true,
	"alertmanager_receivers_firewall_block_private_addresses":                    true,
	"align_queries_with_step":                                                    true,
	"cache_unaligned_requests":                                                   true,
	"cardinality_analysis_enabled":                                               true,
	"cardinality_analysis_max_results":                                           true,
	"cardinality_sharding_max_sharded_queries":                                   true,
	"compactor_block_upload_enabled":                                             true,
	"compactor_block_upload_max_block_size_bytes":                                true,
	"compactor_block_upload_validation_enabled":                                  true,
	"compactor_block_upload_verify_chunks":                                       true,
	"compactor_blocks_retention_period":                                          true,
	"compactor_in_memory_tenant_meta_cache_size":                                 true,
	"compactor_max_lookback":                                                     true,
	"compactor_max_per_block_upload_concurrency":                                 true,
	"compactor_ooo_split_and_merge_shards":                                       true,
	"compactor_partial_block_deletion_delay":                                     true,
	"compactor_split_and_merge_shards":                                           true,
	"compactor_split_groups":                                                     true,
	"compactor_tenant_shard_size":                                                true,
	"cost_attribution_cooldown":                                                  true,
	"cost_attribution_labels":                                                    true,
	"early_head_compaction_min_estimated_series_reduction_percentage":            true,
	"early_head_compaction_owned_series_threshold":                               true,
	"enforce_metadata_metric_name":                                               true,
	"float_chunk_encoding":                                                       true,
	"ha_cluster_label":                                                           true,
	"ha_max_clusters":                                                            true,
	"ha_replica_label":                                                           true,
	"ha_tracker_failover_timeout":                                                true,
	"ha_tracker_per_sample_dedupe":                                               true,
	"ha_tracker_sample_failover_timeout":                                         true,
	"ha_tracker_update_timeout":                                                  true,
	"ha_tracker_update_timeout_jitter_max":                                       true,
	"ignore_ooo_exemplars":                                                       true,
	"ingest_storage_read_consistency":                                            true,
	"ingestion_artificial_delay":                                                 true,
	"ingestion_artificial_delay_condition_for_tenants_with_id_greater_than":      true,
	"ingestion_artificial_delay_condition_for_tenants_with_less_than_max_series": true,
	"ingestion_artificial_delay_duration_for_tenants_with_id_greater_than":       true,
	"ingestion_artificial_delay_duration_for_tenants_with_less_than_max_series":  true,
	"ingestion_partitions_tenant_shard_size":                                     true,
	"ingestion_partitions_tenant_write_shard_size":                               true,
	"ingestion_tenant_shard_size":                                                true,
	"label_names_and_values_results_max_size_bytes":                              true,
	"label_values_max_cardinality_label_names_per_request":                       true,
	"labels_query_optimizer_enabled":                                             true,
	"max_active_series_additional_custom_trackers":                               true,
	"max_cache_freshness":                                                        true,
	"max_cost_attribution_cardinality":                                           true,
	"max_exemplars_per_series_per_request":                                       true,
	"max_global_exemplars_per_user":                                              true,
	"max_global_metadata_per_metric":                                             true,
	"max_global_metadata_per_user":                                               true,
	"max_label_names_limit":                                                      true,
	"max_label_values_limit":                                                     true,
	"max_labels_query_length":                                                    true,
	"max_metadata_length":                                                        true,
	"max_queriers_per_tenant":                                                    true,
	"max_query_parallelism":                                                      true,
	"max_series_query_limit":                                                     true,
	"metric_relabeling_enabled":                                                  true,
	"out_of_order_blocks_external_label_enabled":                                 true,
	"query_ingesters_within":                                                     true,
	"query_sharding_max_regexp_size_bytes":                                       true,
	"query_sharding_max_sharded_queries":                                         true,
	"query_sharding_total_shards":                                                true,
	"reduce_native_histogram_over_max_buckets":                                   true,
	"results_cache_ttl":                                                          true,
	"results_cache_ttl_for_cardinality_query":                                    true,
	"results_cache_ttl_for_errors":                                               true,
	"results_cache_ttl_for_labels_query":                                         true,
	"results_cache_ttl_for_out_of_order_time_window":                             true,
	"ruler_alertmanager_client_config":                                           true,
	"ruler_evaluation_consistency_max_delay":                                     true,
	"ruler_max_independent_rule_evaluation_concurrency_per_tenant":               true,
	"ruler_min_rule_evaluation_interval":                                         true,
	"ruler_protected_namespaces":                                                 true,
	"ruler_sync_rules_on_changes_enabled":                                        true,
	"ruler_tenant_shard_size":                                                    true,
	"s3_sse_kms_encryption_context":                                              true,
	"s3_sse_kms_key_id":                                                          true,
	"s3_sse_type":                                                                true,
	"separate_metrics_group_label":                                               true,
	"store_gateway_tenant_shard_size":                                            true,
	"store_gateway_tenant_shard_size_per_zone":                                   true,
	"subquery_spin_off_enabled":                                                  true,
}
