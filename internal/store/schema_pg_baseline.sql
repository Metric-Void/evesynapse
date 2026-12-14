-- Squashed PostgreSQL schema baseline through step 241.
-- Used as a single-transaction fast path for fresh databases only;
-- existing databases continue to upgrade via schema_pg/*.sql.

CREATE EXTENSION IF NOT EXISTS "pg_trgm";

CREATE SEQUENCE "battle_fights_merge_seq" START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE SEQUENCE "fleet_report_seq" START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;

CREATE TABLE "abyssal_family_fit" (
  "family" text NOT NULL,
  "comps" bigint DEFAULT 0 NOT NULL,
  "n_eff" double precision DEFAULT 0 NOT NULL,
  "holdout_n" bigint DEFAULT 0 NOT NULL,
  "sales_n" bigint DEFAULT 0 NOT NULL,
  "mae_ladder" double precision,
  "mae_model" double precision,
  "bias_model" double precision,
  "use_model" boolean DEFAULT false NOT NULL,
  "fitted_at" timestamp with time zone NOT NULL,
  CONSTRAINT "abyssal_family_fit_pkey" PRIMARY KEY (family)
);

CREATE TABLE "abyssal_family_weights" (
  "family" text NOT NULL,
  "attribute_id" bigint NOT NULL,
  "weight" double precision DEFAULT 0 NOT NULL,
  "penalty_only" boolean DEFAULT false NOT NULL,
  CONSTRAINT "abyssal_family_weights_pkey" PRIMARY KEY (family, attribute_id)
);

CREATE TABLE "abyssal_item_values_daily" (
  "item_id" bigint NOT NULL,
  "day" date NOT NULL,
  "value" double precision NOT NULL,
  "low" double precision NOT NULL,
  "high" double precision NOT NULL,
  "range_low" double precision,
  "range_high" double precision,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "abyssal_item_values_daily_pkey" PRIMARY KEY (item_id, day)
);

CREATE TABLE "abyssal_items" (
  "item_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "source_type_id" bigint DEFAULT 0 NOT NULL,
  "mutator_type_id" bigint DEFAULT 0 NOT NULL,
  "created_by" bigint DEFAULT 0 NOT NULL,
  "attributes" jsonb DEFAULT '[]'::jsonb NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "first_seen_at" timestamp with time zone NOT NULL,
  "last_seen_at" timestamp with time zone NOT NULL,
  "family" text DEFAULT ''::text NOT NULL,
  "score" double precision,
  "percentiles" jsonb DEFAULT '{}'::jsonb NOT NULL,
  "derived_stats" jsonb DEFAULT '[]'::jsonb NOT NULL,
  "est_value" double precision,
  "est_low" double precision,
  "est_high" double precision,
  "est_basis" text DEFAULT ''::text NOT NULL,
  "est_scope" text DEFAULT ''::text NOT NULL,
  "est_comps" bigint DEFAULT 0 NOT NULL,
  "premium_mult" double precision DEFAULT 1 NOT NULL,
  "cap_attribute_id" bigint DEFAULT 0 NOT NULL,
  "cap_kind" text DEFAULT ''::text NOT NULL,
  "recreation_cost" double precision,
  "recreation_attempts" double precision,
  "primary_abs" double precision,
  "scored_at" timestamp with time zone,
  "ladder_value" double precision,
  "ladder_lo_type_id" bigint DEFAULT 0 NOT NULL,
  "ladder_hi_type_id" bigint DEFAULT 0 NOT NULL,
  "market_calib" double precision DEFAULT 1 NOT NULL,
  "market_basis" text DEFAULT 'factor'::text NOT NULL,
  CONSTRAINT "abyssal_items_pkey" PRIMARY KEY (item_id)
);

CREATE TABLE "abyssal_mappings" (
  "mutator_type_id" bigint NOT NULL,
  "applicable_type_id" bigint NOT NULL,
  "resulting_type_id" bigint NOT NULL,
  "sde_build" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "abyssal_mappings_pkey" PRIMARY KEY (mutator_type_id, applicable_type_id)
);

CREATE TABLE "abyssal_probes" (
  "item_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "is_dynamic" boolean DEFAULT false NOT NULL,
  "probed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "abyssal_probes_pkey" PRIMARY KEY (item_id)
);

CREATE TABLE "abyssal_ranges" (
  "mutator_type_id" bigint NOT NULL,
  "attribute_id" bigint NOT NULL,
  "min_mult" double precision NOT NULL,
  "max_mult" double precision NOT NULL,
  "sde_build" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "abyssal_ranges_pkey" PRIMARY KEY (mutator_type_id, attribute_id)
);

CREATE TABLE "abyssal_sightings" (
  "item_id" bigint NOT NULL,
  "contract_id" bigint NOT NULL,
  "contract_type" text DEFAULT ''::text NOT NULL,
  "price" double precision DEFAULT 0 NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "location_id" bigint DEFAULT 0 NOT NULL,
  "date_expired" timestamp with time zone,
  "first_seen_at" timestamp with time zone NOT NULL,
  "last_seen_at" timestamp with time zone NOT NULL,
  "departed_at" timestamp with time zone,
  "depart_kind" text,
  "bid_count" bigint,
  "top_bid" double precision,
  "issuer_id" bigint,
  "abyssal_lines" bigint,
  "wanted_lines" bigint,
  "other_lines" bigint,
  "other_unpriced" bigint,
  "other_value" double precision,
  "sold_at" timestamp with time zone,
  "sale_probed_at" timestamp with time zone,
  "sale_probe_status" bigint,
  CONSTRAINT "abyssal_sightings_pkey" PRIMARY KEY (item_id, contract_id)
);

CREATE TABLE "abyssal_wants" (
  "item_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "key_id" bigint,
  "requested_at" timestamp with time zone NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "attempts" bigint DEFAULT 0 NOT NULL,
  "tried_at" timestamp with time zone,
  "source" text DEFAULT 'api'::text NOT NULL,
  "user_id" bigint,
  CONSTRAINT "abyssal_wants_pkey" PRIMARY KEY (item_id),
  CONSTRAINT "abyssal_wants_source_key_check" CHECK (source <> 'api'::text OR key_id IS NOT NULL)
);

CREATE TABLE "account_link_choices" (
  "user_id" bigint NOT NULL,
  "choice" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "account_link_choices_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "admin_audit" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "at" timestamp with time zone NOT NULL,
  "action" text NOT NULL,
  "user_id" bigint NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "character_name" text DEFAULT ''::text NOT NULL,
  "target" text DEFAULT ''::text NOT NULL,
  "detail" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "admin_audit_pkey" PRIMARY KEY (id)
);

CREATE TABLE "admin_owners" (
  "character_id" bigint NOT NULL,
  "owner_hash" text NOT NULL,
  "pinned_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "admin_owners_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "alliance_bridges" (
  "structure_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  "from_system" bigint NOT NULL,
  "to_system" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "alliance_bridges_pkey" PRIMARY KEY (structure_id)
);

CREATE TABLE "alliance_records" (
  "alliance_id" bigint NOT NULL,
  "payload" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "fetched_at" timestamp with time zone,
  "priority" bigint DEFAULT 0 NOT NULL,
  "noted_at" timestamp with time zone,
  CONSTRAINT "alliance_records_pkey" PRIMARY KEY (alliance_id)
);

CREATE TABLE "api_key_usage" (
  "key_id" bigint NOT NULL,
  "day" text NOT NULL,
  "requests" bigint DEFAULT 0 NOT NULL,
  "refused" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "api_key_usage_pkey" PRIMARY KEY (key_id, day)
);

CREATE TABLE "api_keys" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "user_id" bigint NOT NULL,
  "name" text NOT NULL,
  "prefix" text NOT NULL,
  "key_hash" text NOT NULL,
  "daily_quota" bigint DEFAULT 20000 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_used_at" timestamp with time zone,
  "revoked_at" timestamp with time zone,
  CONSTRAINT "api_keys_pkey" PRIMARY KEY (id),
  CONSTRAINT "api_keys_key_hash_key" UNIQUE (key_hash)
);

CREATE TABLE "appraisal_anonymous_owner" (
  "id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  CONSTRAINT "appraisal_anonymous_owner_pkey" PRIMARY KEY (id),
  CONSTRAINT "appraisal_anonymous_owner_id_check" CHECK (id = 1)
);

CREATE TABLE "appraisal_cookie_secrets" (
  "id" bigint NOT NULL,
  "secret" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "appraisal_cookie_secrets_pkey" PRIMARY KEY (id),
  CONSTRAINT "appraisal_cookie_secrets_id_check" CHECK (id = 1)
);

CREATE TABLE "asset_item_values" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "item_id" bigint NOT NULL,
  "location_id" bigint NOT NULL,
  "location_type" text DEFAULT ''::text NOT NULL,
  "division" text DEFAULT ''::text NOT NULL,
  "parent_item_id" bigint DEFAULT 0 NOT NULL,
  "ancestor_ids" bigint[] DEFAULT '{}'::bigint[] NOT NULL,
  "has_children" boolean DEFAULT false NOT NULL,
  "type_id" bigint NOT NULL,
  "group_id" bigint DEFAULT 0 NOT NULL,
  "category_id" bigint DEFAULT 0 NOT NULL,
  "meta_group" integer DEFAULT 0 NOT NULL,
  "is_ship" boolean DEFAULT false NOT NULL,
  "is_singleton" boolean DEFAULT false NOT NULL,
  "is_blueprint_copy" boolean DEFAULT false NOT NULL,
  "is_abyssal" boolean DEFAULT false NOT NULL,
  "assembled" boolean DEFAULT false NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "type_name" text DEFAULT ''::text NOT NULL,
  "quantity" bigint DEFAULT 0 NOT NULL,
  "volume" double precision DEFAULT 0 NOT NULL,
  "est_value" double precision DEFAULT 0 NOT NULL,
  "value_buy" double precision DEFAULT 0 NOT NULL,
  "has_value" boolean DEFAULT false NOT NULL,
  "has_buy" boolean DEFAULT false NOT NULL,
  "inside_est_value" double precision DEFAULT 0 NOT NULL,
  "inside_value_buy" double precision DEFAULT 0 NOT NULL,
  "inside_volume" double precision DEFAULT 0 NOT NULL,
  "inside_stacks" integer DEFAULT 0 NOT NULL,
  "inside_unpriced" integer DEFAULT 0 NOT NULL,
  "sub_slots" integer DEFAULT 0 NOT NULL,
  "high_slots" integer DEFAULT 0 NOT NULL,
  "mid_slots" integer DEFAULT 0 NOT NULL,
  "low_slots" integer DEFAULT 0 NOT NULL,
  "rig_slots" integer DEFAULT 0 NOT NULL,
  "cargo_stacks" integer DEFAULT 0 NOT NULL,
  "price_tier" text DEFAULT ''::text NOT NULL,
  "price_asof" timestamp with time zone,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "asset_item_values_pkey" PRIMARY KEY (user_id, character_id, item_id)
);

CREATE TABLE "asset_location_values" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "location_id" bigint NOT NULL,
  "location_type" text DEFAULT ''::text NOT NULL,
  "est_value" double precision DEFAULT 0 NOT NULL,
  "priced_stacks" bigint DEFAULT 0 NOT NULL,
  "total_stacks" bigint DEFAULT 0 NOT NULL,
  "total_items" bigint DEFAULT 0 NOT NULL,
  "ships" bigint DEFAULT 0 NOT NULL,
  "volume" double precision DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  "value_buy" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "asset_location_values_pkey" PRIMARY KEY (user_id, character_id, location_id)
);

CREATE TABLE "battle_fight_findings" (
  "fight_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "rule" text NOT NULL,
  "text" text NOT NULL,
  CONSTRAINT "battle_fight_findings_pkey" PRIMARY KEY (fight_id, seq)
);

CREATE TABLE "battle_fight_kills" (
  "fight_id" bigint NOT NULL,
  "killmail_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  "at_second" integer NOT NULL,
  "loss" boolean NOT NULL,
  "victim_character_id" bigint DEFAULT 0 NOT NULL,
  "victim_name" text DEFAULT ''::text NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "damage_taken" bigint DEFAULT 0 NOT NULL,
  "my_damage" bigint DEFAULT 0 NOT NULL,
  "ttk_seconds" integer DEFAULT '-1'::integer NOT NULL,
  "value_isk" double precision,
  CONSTRAINT "battle_fight_kills_pkey" PRIMARY KEY (fight_id, killmail_id)
);

CREATE TABLE "battle_fight_moments" (
  "fight_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "kind" text NOT NULL,
  "at_second" integer NOT NULL,
  "end_second" integer NOT NULL,
  "title" text NOT NULL,
  "brief" text DEFAULT ''::text NOT NULL,
  "detail" text NOT NULL,
  CONSTRAINT "battle_fight_moments_pkey" PRIMARY KEY (fight_id, seq)
);

CREATE TABLE "battle_fight_parties" (
  "fight_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "name" text NOT NULL,
  "ticker" text DEFAULT ''::text NOT NULL,
  "hull" text DEFAULT ''::text NOT NULL,
  "hull_type_id" bigint DEFAULT 0 NOT NULL,
  "pilot" boolean DEFAULT false NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "damage_out" bigint DEFAULT 0 NOT NULL,
  "damage_in" bigint DEFAULT 0 NOT NULL,
  "reps_out" bigint DEFAULT 0 NOT NULL,
  "reps_in" bigint DEFAULT 0 NOT NULL,
  "cap_out" bigint DEFAULT 0 NOT NULL,
  "cap_in" bigint DEFAULT 0 NOT NULL,
  "first_at" timestamp with time zone NOT NULL,
  "last_at" timestamp with time zone NOT NULL,
  "died" boolean DEFAULT false NOT NULL,
  CONSTRAINT "battle_fight_parties_pkey" PRIMARY KEY (fight_id, seq)
);

CREATE TABLE "battle_fight_series" (
  "fight_id" bigint NOT NULL,
  "series" text NOT NULL,
  "slices" text DEFAULT ''::text NOT NULL,
  "chart" text DEFAULT ''::text NOT NULL,
  "aligned" text DEFAULT ''::text NOT NULL,
  "aligned_at" timestamp with time zone,
  CONSTRAINT "battle_fight_series_pkey" PRIMARY KEY (fight_id)
);

CREATE TABLE "battle_fight_tackles" (
  "fight_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "from_name" text NOT NULL,
  "to_name" text NOT NULL,
  "kind" text NOT NULL,
  "first_at" timestamp with time zone NOT NULL,
  "attempts" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "battle_fight_tackles_pkey" PRIMARY KEY (fight_id, seq)
);

CREATE TABLE "battle_fight_weapons" (
  "fight_id" bigint NOT NULL,
  "party_seq" integer NOT NULL,
  "dir" text NOT NULL,
  "weapon" text NOT NULL,
  "weapon_type_id" bigint DEFAULT 0 NOT NULL,
  "shots" bigint DEFAULT 0 NOT NULL,
  "damage" bigint DEFAULT 0 NOT NULL,
  "q_miss" bigint DEFAULT 0 NOT NULL,
  "q_graze" bigint DEFAULT 0 NOT NULL,
  "q_glance" bigint DEFAULT 0 NOT NULL,
  "q_hit" bigint DEFAULT 0 NOT NULL,
  "q_penetrate" bigint DEFAULT 0 NOT NULL,
  "q_smash" bigint DEFAULT 0 NOT NULL,
  "q_wreck" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "battle_fight_weapons_pkey" PRIMARY KEY (fight_id, party_seq, dir, weapon)
);

CREATE TABLE "battle_fights" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "listener" text NOT NULL,
  "session_file" text DEFAULT ''::text NOT NULL,
  "started_at" timestamp with time zone NOT NULL,
  "ended_at" timestamp with time zone NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "system_from" text DEFAULT ''::text NOT NULL,
  "hull_type_id" bigint DEFAULT 0 NOT NULL,
  "hull_from" text DEFAULT ''::text NOT NULL,
  "damage_out" bigint DEFAULT 0 NOT NULL,
  "damage_in" bigint DEFAULT 0 NOT NULL,
  "reps_out" bigint DEFAULT 0 NOT NULL,
  "reps_in" bigint DEFAULT 0 NOT NULL,
  "cap_in" bigint DEFAULT 0 NOT NULL,
  "peak_in_dps" bigint DEFAULT 0 NOT NULL,
  "peak_in_at" integer DEFAULT 0 NOT NULL,
  "pilots" integer DEFAULT 0 NOT NULL,
  "kills" integer DEFAULT 0 NOT NULL,
  "losses" integer DEFAULT 0 NOT NULL,
  "isk_destroyed" double precision DEFAULT 0 NOT NULL,
  "isk_lost" double precision DEFAULT 0 NOT NULL,
  "outcome" text DEFAULT 'nokill'::text NOT NULL,
  "spark_out" text DEFAULT ''::text NOT NULL,
  "spark_in" text DEFAULT ''::text NOT NULL,
  "lines" integer DEFAULT 0 NOT NULL,
  "unparsed" integer DEFAULT 0 NOT NULL,
  "share_token" text NOT NULL,
  "shared" boolean DEFAULT false NOT NULL,
  "received_at" timestamp with time zone NOT NULL,
  "correlated_at" timestamp with time zone,
  "merge_digest" text DEFAULT ''::text NOT NULL,
  "merge_dirty_seq" bigint,
  CONSTRAINT "battle_fights_pkey" PRIMARY KEY (id),
  CONSTRAINT "battle_fights_character_id_started_at_key" UNIQUE (character_id, started_at),
  CONSTRAINT "battle_fights_share_token_key" UNIQUE (share_token)
);

CREATE TABLE "blueprint_buildable" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "item_id" bigint NOT NULL,
  "blueprint_type" bigint NOT NULL,
  "total_materials" bigint DEFAULT 0 NOT NULL,
  "has_skills" boolean NOT NULL,
  "has_materials" boolean NOT NULL,
  "missing_skills" text DEFAULT ''::text NOT NULL,
  "short_materials" bigint DEFAULT 0 NOT NULL,
  "any_skills" boolean NOT NULL,
  "any_materials" boolean NOT NULL,
  "any_missing_skills" text DEFAULT ''::text NOT NULL,
  "any_short_materials" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "blueprint_buildable_pkey" PRIMARY KEY (character_id, item_id)
);

CREATE TABLE "blueprint_buildable_folds" (
  "user_id" bigint NOT NULL,
  "characters" text NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "blueprint_buildable_folds_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "blueprint_formula_inputs" (
  "type_id" bigint NOT NULL,
  "bp_class" text NOT NULL,
  "bpo_price" double precision DEFAULT 0 NOT NULL,
  "max_runs" integer DEFAULT 0 NOT NULL,
  "copy_time_sec" bigint DEFAULT 0 NOT NULL,
  "res_me_time_sec" bigint DEFAULT 0 NOT NULL,
  "res_te_time_sec" bigint DEFAULT 0 NOT NULL,
  "eiv" double precision DEFAULT 0 NOT NULL,
  "product_net_margin" double precision DEFAULT 0 NOT NULL,
  "product_liquid" boolean DEFAULT false NOT NULL,
  "inv_expected_cost" double precision DEFAULT 0 NOT NULL,
  "inv_base_runs" integer DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "blueprint_formula_inputs_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "blueprint_pins" (
  "user_id" bigint NOT NULL,
  "blueprint_type_id" bigint NOT NULL,
  "pinned_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "blueprint_pins_pkey" PRIMARY KEY (user_id, blueprint_type_id)
);

CREATE TABLE "bot_guard_secrets" (
  "id" bigint NOT NULL,
  "secret" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "bot_guard_secrets_pkey" PRIMARY KEY (id),
  CONSTRAINT "bot_guard_secrets_id_check" CHECK (id = 1)
);

CREATE TABLE "briefing_dismissals" (
  "user_id" bigint NOT NULL,
  "line_key" text NOT NULL,
  "dismissed_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "briefing_dismissals_pkey" PRIMARY KEY (user_id, line_key)
);

CREATE TABLE "character_corporations" (
  "character_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "character_corporations_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "character_snapshots" (
  "character_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "payload" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "cached_until" timestamp with time zone,
  "etag" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "character_snapshots_pkey" PRIMARY KEY (character_id, kind)
);

CREATE TABLE "characters" (
  "character_id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "access_token" text DEFAULT ''::text NOT NULL,
  "refresh_token" text DEFAULT ''::text NOT NULL,
  "token_expiry" timestamp with time zone,
  "scopes" text DEFAULT ''::text NOT NULL,
  "cached_until" timestamp with time zone,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "owner_hash" text DEFAULT ''::text NOT NULL,
  "tags" text DEFAULT ''::text NOT NULL,
  "link_state" text DEFAULT 'ok'::text NOT NULL,
  "link_state_at" timestamp with time zone,
  CONSTRAINT "characters_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "clone_names" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "clone_id" bigint NOT NULL,
  "custom_name" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "clone_names_pkey" PRIMARY KEY (user_id, character_id, clone_id)
);

CREATE TABLE "communities" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "slug" text NOT NULL,
  "name" text NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "join_policy" text DEFAULT 'approval'::text NOT NULL,
  "listed" boolean DEFAULT false NOT NULL,
  "invite_token" text,
  "member_count" integer DEFAULT 0 NOT NULL,
  "pending_count" integer DEFAULT 0 NOT NULL,
  "created_by_character" bigint NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "archived_at" timestamp with time zone,
  CONSTRAINT "communities_pkey" PRIMARY KEY (id),
  CONSTRAINT "communities_invite_token_key" UNIQUE (invite_token),
  CONSTRAINT "communities_slug_key" UNIQUE (slug),
  CONSTRAINT "communities_join_policy_check" CHECK (join_policy = ANY (ARRAY['open'::text, 'approval'::text, 'invite'::text]))
);

CREATE TABLE "community_members" (
  "community_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "name" text NOT NULL,
  "role" text DEFAULT 'member'::text NOT NULL,
  "state" text DEFAULT 'active'::text NOT NULL,
  "joined_at" timestamp with time zone DEFAULT now() NOT NULL,
  "added_by" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "community_members_pkey" PRIMARY KEY (community_id, character_id),
  CONSTRAINT "community_members_check" CHECK (role = 'member'::text OR state = 'active'::text),
  CONSTRAINT "community_members_role_check" CHECK (role = ANY (ARRAY['leader'::text, 'admin'::text, 'member'::text])),
  CONSTRAINT "community_members_state_check" CHECK (state = ANY (ARRAY['active'::text, 'pending'::text, 'banned'::text]))
);

CREATE TABLE "contract_details" (
  "contract_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "payload" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  CONSTRAINT "contract_details_pkey" PRIMARY KEY (contract_id)
);

CREATE TABLE "corp_kill_coverage" (
  "corporation_id" bigint NOT NULL,
  "backfilled_at" timestamp with time zone NOT NULL,
  CONSTRAINT "corp_kill_coverage_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "corp_permissions" (
  "corporation_id" bigint NOT NULL,
  "permission" text NOT NULL,
  "kind" text NOT NULL,
  "ref" text DEFAULT ''::text NOT NULL,
  "updated_by" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "corp_permissions_pkey" PRIMARY KEY (corporation_id, permission)
);

CREATE TABLE "corp_structure_rigs" (
  "structure_id" bigint NOT NULL,
  "corp_id" bigint NOT NULL,
  "me_rig" text DEFAULT 'none'::text NOT NULL,
  "te_rig" text DEFAULT 'none'::text NOT NULL,
  "rigs_known" boolean DEFAULT false NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "corp_structure_rigs_pkey" PRIMARY KEY (structure_id)
);

CREATE TABLE "corporation_records" (
  "corporation_id" bigint NOT NULL,
  "payload" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "fetched_at" timestamp with time zone,
  "priority" bigint DEFAULT 0 NOT NULL,
  "noted_at" timestamp with time zone,
  CONSTRAINT "corporation_records_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "demo_state" (
  "id" bigint NOT NULL,
  "last_reset_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "demo_state_pkey" PRIMARY KEY (id)
);

CREATE TABLE "discord_channel_access" (
  "guild_id" text NOT NULL,
  "channel_id" text NOT NULL,
  "role_id" text NOT NULL,
  "set_by" bigint DEFAULT 0 NOT NULL,
  "set_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "discord_channel_access_pkey" PRIMARY KEY (guild_id, channel_id, role_id)
);

CREATE TABLE "discord_guilds" (
  "guild_id" text NOT NULL,
  "name" text NOT NULL,
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "added_by" bigint NOT NULL,
  "added_at" timestamp with time zone DEFAULT now() NOT NULL,
  "role_linked" text DEFAULT ''::text NOT NULL,
  "role_member" text DEFAULT ''::text NOT NULL,
  "ops_channel" text DEFAULT ''::text NOT NULL,
  "auto_join" boolean DEFAULT true NOT NULL,
  "kick_enabled" boolean DEFAULT false NOT NULL,
  "kick_exempt_roles" text DEFAULT ''::text NOT NULL,
  "kick_checked_at" timestamp with time zone,
  CONSTRAINT "discord_guilds_pkey" PRIMARY KEY (guild_id),
  CONSTRAINT "discord_guilds_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text]))
);

CREATE TABLE "discord_links" (
  "user_id" bigint NOT NULL,
  "discord_id" text NOT NULL,
  "username" text NOT NULL,
  "linked_at" timestamp with time zone DEFAULT now() NOT NULL,
  "dm_notifications" boolean DEFAULT false NOT NULL,
  "dm_problem" text DEFAULT ''::text NOT NULL,
  "dm_problem_at" timestamp with time zone,
  "access_token" text DEFAULT ''::text NOT NULL,
  "refresh_token" text DEFAULT ''::text NOT NULL,
  "token_expiry" timestamp with time zone,
  CONSTRAINT "discord_links_pkey" PRIMARY KEY (user_id),
  CONSTRAINT "discord_links_discord_id_key" UNIQUE (discord_id)
);

CREATE TABLE "discord_ops_shares" (
  "corporation_id" bigint NOT NULL,
  "set_by" bigint NOT NULL,
  "set_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "discord_ops_shares_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "discord_role_grants" (
  "discord_id" text NOT NULL,
  "guild_id" text NOT NULL,
  "roles" text NOT NULL,
  "is_member" boolean DEFAULT true NOT NULL,
  "checked_at" timestamp with time zone DEFAULT now() NOT NULL,
  "wanted" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "discord_role_grants_pkey" PRIMARY KEY (discord_id, guild_id)
);

CREATE TABLE "discord_role_rules" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "guild_id" text NOT NULL,
  "kind" text NOT NULL,
  "ref" text DEFAULT ''::text NOT NULL,
  "role_id" text NOT NULL,
  "created_by" bigint DEFAULT 0 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "discord_role_rules_pkey" PRIMARY KEY (id),
  CONSTRAINT "discord_role_rules_guild_id_kind_ref_role_id_key" UNIQUE (guild_id, kind, ref, role_id),
  CONSTRAINT "discord_role_rules_kind_check" CHECK (kind = ANY (ARRAY['linked'::text, 'member'::text, 'corp'::text, 'ceo'::text, 'eve_role'::text, 'group'::text]))
);

CREATE TABLE "doctrine_fit_readiness" (
  "user_id" bigint NOT NULL,
  "fit_id" bigint NOT NULL,
  "doctrine_id" bigint NOT NULL,
  "ready_ids" bigint[] DEFAULT '{}'::bigint[] NOT NULL,
  "near_character" bigint DEFAULT 0 NOT NULL,
  "near_missing" text DEFAULT ''::text NOT NULL,
  "near_missing_n" integer DEFAULT 0 NOT NULL,
  "near_sp" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "doctrine_fit_readiness_pkey" PRIMARY KEY (user_id, fit_id)
);

CREATE TABLE "doctrine_fits" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "doctrine_id" bigint NOT NULL,
  "name" text NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "items_json" text DEFAULT '{}'::text NOT NULL,
  "fleet_role" text DEFAULT ''::text NOT NULL,
  "note" text DEFAULT ''::text NOT NULL,
  "added_by" bigint DEFAULT 0 NOT NULL,
  "added_at" timestamp with time zone DEFAULT now() NOT NULL,
  "boosts_json" text,
  "search_text" text,
  "fit_tags" text,
  CONSTRAINT "doctrine_fits_pkey" PRIMARY KEY (id)
);

CREATE TABLE "doctrine_readiness" (
  "user_id" bigint NOT NULL,
  "doctrine_id" bigint NOT NULL,
  "fits" integer NOT NULL,
  "fits_flyable" integer NOT NULL,
  "pilots" integer NOT NULL,
  "pilots_ready" integer NOT NULL,
  "near_character" bigint DEFAULT 0 NOT NULL,
  "near_fit" bigint DEFAULT 0 NOT NULL,
  "near_missing" text DEFAULT ''::text NOT NULL,
  "near_missing_n" integer DEFAULT 0 NOT NULL,
  "near_sp" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "doctrine_readiness_pkey" PRIMARY KEY (user_id, doctrine_id)
);

CREATE TABLE "doctrine_readiness_folds" (
  "user_id" bigint NOT NULL,
  "inputs" text NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "doctrine_readiness_folds_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "doctrines" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "corporation_id" bigint NOT NULL,
  "name" text NOT NULL,
  "category" text DEFAULT ''::text NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "tags" text DEFAULT ''::text NOT NULL,
  "created_by" bigint DEFAULT 0 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "owner_kind" text DEFAULT 'corporation'::text NOT NULL,
  "owner_id" bigint DEFAULT 0 NOT NULL,
  "visibility" text DEFAULT 'members'::text NOT NULL,
  CONSTRAINT "doctrines_pkey" PRIMARY KEY (id),
  CONSTRAINT "doctrines_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text])),
  CONSTRAINT "doctrines_owner_matches_corporation" CHECK (owner_kind = 'corporation'::text AND owner_id = corporation_id OR owner_kind <> 'corporation'::text AND owner_id > 0 AND corporation_id = (- id)),
  CONSTRAINT "doctrines_visibility_check" CHECK (visibility = ANY (ARRAY['members'::text, 'public'::text]))
);

CREATE TABLE "entity_names" (
  "kind" text NOT NULL,
  "id" bigint NOT NULL,
  "name" text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "entity_names_pkey" PRIMARY KEY (kind, id)
);

CREATE TABLE "esi_name_misses" (
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "missed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "esi_name_misses_pkey" PRIMARY KEY (kind, entity_id)
);

CREATE TABLE "esi_unnamed_ids" (
  "id" bigint NOT NULL,
  "checked_at" timestamp with time zone NOT NULL,
  CONSTRAINT "esi_unnamed_ids_pkey" PRIMARY KEY (id)
);

CREATE TABLE "fit_browse_groups" (
  "family" text NOT NULL,
  "market_group_id" bigint NOT NULL,
  "parent_group_id" bigint DEFAULT 0 NOT NULL,
  "name" text NOT NULL,
  "type_count" integer DEFAULT 0 NOT NULL,
  "icon_type_id" bigint DEFAULT 0 NOT NULL,
  "family_counts" jsonb DEFAULT '{}'::jsonb NOT NULL,
  CONSTRAINT "fit_browse_groups_pkey" PRIMARY KEY (family, market_group_id)
);

CREATE TABLE "fit_browse_types" (
  "family" text NOT NULL,
  "type_id" bigint NOT NULL,
  "market_group_id" bigint NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "fit_browse_types_pkey" PRIMARY KEY (family, type_id)
);

CREATE TABLE "fit_ratings" (
  "fit_id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  "stars" smallint NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "fit_ratings_pkey" PRIMARY KEY (fit_id, user_id),
  CONSTRAINT "fit_ratings_stars_check" CHECK (stars >= 1 AND stars <= 5)
);

CREATE TABLE "fitting_anonymous_owner" (
  "id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  CONSTRAINT "fitting_anonymous_owner_pkey" PRIMARY KEY (id),
  CONSTRAINT "fitting_anonymous_owner_id_check" CHECK (id = 1)
);

CREATE TABLE "fitting_cookie_secrets" (
  "id" bigint NOT NULL,
  "secret" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "fitting_cookie_secrets_pkey" PRIMARY KEY (id),
  CONSTRAINT "fitting_cookie_secrets_id_check" CHECK (id = 1)
);

CREATE TABLE "fleet_battle_detail" (
  "fleet_battle_id" bigint NOT NULL,
  "payload" text NOT NULL,
  CONSTRAINT "fleet_battle_detail_pkey" PRIMARY KEY (fleet_battle_id)
);

CREATE TABLE "fleet_battle_fights" (
  "fleet_battle_id" bigint NOT NULL,
  "fight_id" bigint NOT NULL,
  CONSTRAINT "fleet_battle_fights_pkey" PRIMARY KEY (fleet_battle_id, fight_id)
);

CREATE TABLE "fleet_battle_kills" (
  "fleet_battle_id" bigint NOT NULL,
  "killmail_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  "loss" boolean NOT NULL,
  "victim_character_id" bigint DEFAULT 0 NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "value_isk" double precision,
  CONSTRAINT "fleet_battle_kills_pkey" PRIMARY KEY (fleet_battle_id, killmail_id)
);

CREATE TABLE "fleet_battle_pilots" (
  "fleet_battle_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "damage_out" bigint DEFAULT 0 NOT NULL,
  "damage_in" bigint DEFAULT 0 NOT NULL,
  "reps_out" bigint DEFAULT 0 NOT NULL,
  "kills_on" integer DEFAULT 0 NOT NULL,
  "died" boolean DEFAULT false NOT NULL,
  "has_log" boolean DEFAULT false NOT NULL,
  CONSTRAINT "fleet_battle_pilots_pkey" PRIMARY KEY (fleet_battle_id, character_id)
);

CREATE TABLE "fleet_battle_series" (
  "fleet_battle_id" bigint NOT NULL,
  "payload" text NOT NULL,
  CONSTRAINT "fleet_battle_series_pkey" PRIMARY KEY (fleet_battle_id)
);

CREATE TABLE "fleet_battles" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "op_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "started_at" timestamp with time zone NOT NULL,
  "ended_at" timestamp with time zone NOT NULL,
  "pilots_total" integer DEFAULT 0 NOT NULL,
  "pilots_with_logs" integer DEFAULT 0 NOT NULL,
  "logs_left_out" integer DEFAULT 0 NOT NULL,
  "kills" integer DEFAULT 0 NOT NULL,
  "losses" integer DEFAULT 0 NOT NULL,
  "isk_destroyed" double precision DEFAULT 0 NOT NULL,
  "isk_lost" double precision DEFAULT 0 NOT NULL,
  "unpriced_mails" integer DEFAULT 0 NOT NULL,
  "damage_out" bigint DEFAULT 0 NOT NULL,
  "damage_in" bigint DEFAULT 0 NOT NULL,
  "reps_out" bigint DEFAULT 0 NOT NULL,
  "cap_out" bigint DEFAULT 0 NOT NULL,
  "friendly_fire" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "fleet_battles_pkey" PRIMARY KEY (id),
  CONSTRAINT "fleet_battles_op_id_seq_key" UNIQUE (op_id, seq)
);

CREATE TABLE "fleet_leaders" (
  "period" text NOT NULL,
  "audience" text NOT NULL,
  "scope_kind" text DEFAULT ''::text NOT NULL,
  "scope_id" bigint DEFAULT 0 NOT NULL,
  "board" text NOT NULL,
  "entity_kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "place" integer NOT NULL,
  "fleets" bigint DEFAULT 0 NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "deaths" bigint DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  "points" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "fleet_leaders_pkey" PRIMARY KEY (period, audience, scope_kind, scope_id, board, entity_kind, entity_id)
);

CREATE TABLE "fleet_report_state" (
  "op_id" bigint NOT NULL,
  "dirty_seq" bigint,
  "computed_at" timestamp with time zone,
  CONSTRAINT "fleet_report_state_pkey" PRIMARY KEY (op_id)
);

CREATE TABLE "fleet_score_mails" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "killmail_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "loss" boolean NOT NULL,
  "counts" boolean NOT NULL,
  "value_isk" double precision DEFAULT 0 NOT NULL,
  "value_points" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "fleet_score_mails_pkey" PRIMARY KEY (op_id, character_id, killmail_id)
);

CREATE TABLE "fleet_score_pilots" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "flown_at" timestamp with time zone NOT NULL,
  "seen_in_fleet" boolean DEFAULT false NOT NULL,
  "member_credit" boolean DEFAULT false NOT NULL,
  "public_credit" boolean DEFAULT false NOT NULL,
  CONSTRAINT "fleet_score_pilots_pkey" PRIMARY KEY (op_id, character_id)
);

CREATE TABLE "foresight_targets" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "event_kind" text NOT NULL,
  "event_key" text NOT NULL,
  "target_kind" text NOT NULL,
  "subject_id" bigint DEFAULT 0 NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "detail" text DEFAULT ''::text NOT NULL,
  "view_key" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "expires_at" timestamp with time zone NOT NULL,
  "warmed_at" timestamp with time zone,
  "calls" bigint DEFAULT 0 NOT NULL,
  "opened_at" timestamp with time zone,
  CONSTRAINT "foresight_targets_pkey" PRIMARY KEY (id),
  CONSTRAINT "foresight_targets_user_id_event_key_target_kind_subject_id__key" UNIQUE (user_id, event_key, target_kind, subject_id, region_id, detail)
);

CREATE TABLE "global_notice_audit" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "notice_id" bigint NOT NULL,
  "action" text NOT NULL,
  "user_id" bigint NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "character_name" text DEFAULT ''::text NOT NULL,
  "title" text NOT NULL,
  "severity" text NOT NULL,
  "body_md" text DEFAULT ''::text NOT NULL,
  "ends_at" timestamp with time zone NOT NULL,
  "at" timestamp with time zone NOT NULL,
  CONSTRAINT "global_notice_audit_pkey" PRIMARY KEY (id),
  CONSTRAINT "global_notice_audit_action_check" CHECK (action = ANY (ARRAY['publish'::text, 'edit'::text, 'retire'::text, 'urgent'::text]))
);

CREATE TABLE "global_notice_dismissals" (
  "user_id" bigint NOT NULL,
  "notice_id" bigint NOT NULL,
  "dismissed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "global_notice_dismissals_pkey" PRIMARY KEY (user_id, notice_id)
);

CREATE TABLE "global_notices" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "title" text NOT NULL,
  "severity" text NOT NULL,
  "body_md" text DEFAULT ''::text NOT NULL,
  "body_html" text DEFAULT ''::text NOT NULL,
  "urgent" boolean DEFAULT false NOT NULL,
  "urgent_sent_at" timestamp with time zone,
  "starts_at" timestamp with time zone NOT NULL,
  "ends_at" timestamp with time zone NOT NULL,
  "retired_at" timestamp with time zone,
  "created_by" bigint NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "global_notices_pkey" PRIMARY KEY (id),
  CONSTRAINT "global_notices_body_md_check" CHECK (char_length(body_md) <= 8000),
  CONSTRAINT "global_notices_severity_check" CHECK (severity = ANY (ARRAY['info'::text, 'promo'::text, 'warning'::text, 'critical'::text])),
  CONSTRAINT "global_notices_title_check" CHECK (char_length(title) >= 1 AND char_length(title) <= 120)
);

CREATE TABLE "global_snapshots" (
  "kind" text NOT NULL,
  "payload" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "cached_until" timestamp with time zone NOT NULL,
  "etag" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "global_snapshots_pkey" PRIMARY KEY (kind)
);

CREATE TABLE "guide_price_wants" (
  "id" bigint NOT NULL,
  "wanted_at" timestamp with time zone NOT NULL,
  CONSTRAINT "guide_price_wants_pkey" PRIMARY KEY (id),
  CONSTRAINT "guide_price_wants_id_check" CHECK (id = 1)
);

CREATE TABLE "guide_prices" (
  "type_id" bigint NOT NULL,
  "adjusted_price" double precision DEFAULT 0 NOT NULL,
  "average_price" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "guide_prices_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "guide_prices_meta" (
  "id" bigint NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "cached_until" timestamp with time zone NOT NULL,
  CONSTRAINT "guide_prices_meta_pkey" PRIMARY KEY (id),
  CONSTRAINT "guide_prices_meta_id_check" CHECK (id = 1)
);

CREATE TABLE "industry_bp_summary" (
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "blueprint_type_id" bigint NOT NULL,
  "product_type_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "side" text NOT NULL,
  "me" bigint NOT NULL,
  "bonus_bp" integer NOT NULL,
  "jobs" bigint DEFAULT 0 NOT NULL,
  "runs" bigint DEFAULT 0 NOT NULL,
  "units" bigint DEFAULT 0 NOT NULL,
  "units_sold" bigint DEFAULT 0 NOT NULL,
  "units_lost" bigint DEFAULT 0 NOT NULL,
  "units_mixed" bigint DEFAULT 0 NOT NULL,
  "units_at_market" bigint DEFAULT 0 NOT NULL,
  "a_revenue" double precision DEFAULT 0 NOT NULL,
  "a_tax" double precision DEFAULT 0 NOT NULL,
  "a_cost" double precision DEFAULT 0 NOT NULL,
  "b_output" double precision DEFAULT 0 NOT NULL,
  "b_inputs" double precision DEFAULT 0 NOT NULL,
  "b_job" double precision DEFAULT 0 NOT NULL,
  "b_priced" boolean DEFAULT false NOT NULL,
  "b_at_landing" boolean DEFAULT false NOT NULL,
  "job_cost_per_run" double precision DEFAULT 0 NOT NULL,
  "eiv_per_run" double precision DEFAULT 0 NOT NULL,
  "tax_rate" double precision DEFAULT 0 NOT NULL,
  "broker_rate" double precision DEFAULT 0 NOT NULL,
  "c_total" double precision DEFAULT 0 NOT NULL,
  "c_priced" boolean DEFAULT false NOT NULL,
  "c_missing_type_id" bigint DEFAULT 0 NOT NULL,
  "c_fallback" boolean DEFAULT false NOT NULL,
  "c_as_of" timestamp with time zone,
  "folded_at" timestamp with time zone NOT NULL,
  "invention_cost" double precision DEFAULT 0 NOT NULL,
  "invention_per_run" double precision DEFAULT 0 NOT NULL,
  "invention" text DEFAULT 'none'::text NOT NULL,
  "slot_seconds" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "industry_bp_summary_pkey" PRIMARY KEY (pool_kind, pool_id, blueprint_type_id)
);

CREATE TABLE "industry_cost_indices" (
  "solar_system_id" bigint NOT NULL,
  "activity" text NOT NULL,
  "cost_index" double precision NOT NULL,
  "fetched_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "industry_cost_indices_pkey" PRIMARY KEY (solar_system_id, activity)
);

CREATE TABLE "industry_facility_bonuses" (
  "user_id" bigint NOT NULL,
  "facility_id" bigint NOT NULL,
  "material_bonus" double precision NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "industry_facility_bonuses_pkey" PRIMARY KEY (user_id, facility_id)
);

CREATE TABLE "industry_recipe_values" (
  "region_id" bigint NOT NULL,
  "blueprint_type_id" bigint NOT NULL,
  "me" bigint NOT NULL,
  "bonus_bp" integer NOT NULL,
  "product_type_id" bigint NOT NULL,
  "units_per_run" bigint NOT NULL,
  "inputs_sell" double precision DEFAULT 0 NOT NULL,
  "inputs_buy" double precision DEFAULT 0 NOT NULL,
  "output_sell" double precision DEFAULT 0 NOT NULL,
  "output_buy" double precision DEFAULT 0 NOT NULL,
  "eiv" double precision DEFAULT 0 NOT NULL,
  "priced" boolean DEFAULT false NOT NULL,
  "missing_type_id" bigint DEFAULT 0 NOT NULL,
  "fallback_used" boolean DEFAULT false NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  "priced_buy" boolean DEFAULT false NOT NULL,
  "missing_buy_type_id" bigint DEFAULT 0 NOT NULL,
  "fallback_buy" boolean DEFAULT false NOT NULL,
  CONSTRAINT "industry_recipe_values_pkey" PRIMARY KEY (region_id, blueprint_type_id, me, bonus_bp)
);

CREATE TABLE "intel_channel_grants" (
  "channel_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "target_id" bigint NOT NULL,
  "can_post" boolean DEFAULT false NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_channel_grants_pkey" PRIMARY KEY (channel_id, kind, target_id),
  CONSTRAINT "intel_channel_grants_kind_check" CHECK (kind = ANY (ARRAY['character'::text, 'corporation'::text, 'alliance'::text, 'group'::text]))
);

CREATE TABLE "intel_channel_rules" (
  "channel_id" bigint NOT NULL,
  "rule_kind" text NOT NULL,
  "rule_ref" text DEFAULT ''::text NOT NULL,
  "can_post" boolean DEFAULT false NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_channel_rules_pkey" PRIMARY KEY (channel_id, rule_kind, rule_ref)
);

CREATE TABLE "intel_channels" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "owner_user_id" bigint NOT NULL,
  "name" text NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "owner_kind" text DEFAULT ''::text NOT NULL,
  "owner_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "intel_channels_pkey" PRIMARY KEY (id)
);

CREATE TABLE "intel_gang_groups" (
  "gang_id" bigint NOT NULL,
  "group_id" bigint NOT NULL,
  CONSTRAINT "intel_gang_groups_pkey" PRIMARY KEY (gang_id, group_id)
);

CREATE TABLE "intel_gangs" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "channel_id" bigint NOT NULL,
  "first_seen_at" timestamp with time zone NOT NULL,
  "last_seen_at" timestamp with time zone NOT NULL,
  "last_system_id" bigint DEFAULT 0 NOT NULL,
  "sightings" integer DEFAULT 0 NOT NULL,
  "strength" double precision DEFAULT 0 NOT NULL,
  "closed_at" timestamp with time zone,
  "snapshot" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "intel_gangs_pkey" PRIMARY KEY (id)
);

CREATE TABLE "intel_group_composites" (
  "group_id" bigint NOT NULL,
  "channel_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "composite" text DEFAULT ''::text NOT NULL,
  "previous" text DEFAULT ''::text NOT NULL,
  "members" integer DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  "thread_id" bigint DEFAULT 0 NOT NULL,
  "latest_at" timestamp with time zone,
  CONSTRAINT "intel_group_composites_pkey" PRIMARY KEY (group_id)
);

CREATE TABLE "intel_pairing_codes" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "name" text NOT NULL,
  "code_hash" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "expires_at" timestamp with time zone NOT NULL,
  "used_at" timestamp with time zone,
  CONSTRAINT "intel_pairing_codes_pkey" PRIMARY KEY (id),
  CONSTRAINT "intel_pairing_codes_code_hash_key" UNIQUE (code_hash)
);

CREATE TABLE "intel_pilot_affiliations" (
  "character_id" bigint NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  "checked_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_pilot_affiliations_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "intel_pilot_names" (
  "name_lower" text NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "checked_at" timestamp with time zone NOT NULL,
  "thing" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "intel_pilot_names_pkey" PRIMARY KEY (name_lower)
);

CREATE TABLE "intel_reports" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "channel_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "author_user_id" bigint DEFAULT 0 NOT NULL,
  "author_character_id" bigint DEFAULT 0 NOT NULL,
  "reporter" text DEFAULT ''::text NOT NULL,
  "text" text DEFAULT ''::text NOT NULL,
  "pilots" text DEFAULT ''::text NOT NULL,
  "hostiles" integer DEFAULT 0 NOT NULL,
  "clear" boolean DEFAULT false NOT NULL,
  "scan_id" text DEFAULT ''::text NOT NULL,
  "source" text NOT NULL,
  "seen_at" timestamp with time zone NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "kind" text DEFAULT ''::text NOT NULL,
  "analysis" text DEFAULT ''::text NOT NULL,
  "analysis_pending" boolean DEFAULT false NOT NULL,
  "group_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "intel_reports_pkey" PRIMARY KEY (id)
);

CREATE TABLE "intel_residue_attempts" (
  "report_id" bigint NOT NULL,
  "text_hash" text DEFAULT ''::text NOT NULL,
  "attempts" integer DEFAULT 0 NOT NULL,
  "last_attempt_at" timestamp with time zone,
  "next_attempt_at" timestamp with time zone,
  "dead_reason" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "intel_residue_attempts_pkey" PRIMARY KEY (report_id)
);

CREATE TABLE "intel_residue_calls" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "report_id" bigint NOT NULL,
  "spans" text DEFAULT ''::text NOT NULL,
  "output" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "text_hash" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "intel_residue_calls_pkey" PRIMARY KEY (id)
);

CREATE TABLE "intel_residue_notes" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "report_id" bigint NOT NULL,
  "call_id" bigint DEFAULT 0 NOT NULL,
  "span" text DEFAULT ''::text NOT NULL,
  "kind" text DEFAULT ''::text NOT NULL,
  "entity_id" bigint DEFAULT 0 NOT NULL,
  "entity_name" text DEFAULT ''::text NOT NULL,
  "n" integer DEFAULT 0 NOT NULL,
  "unconfirmed" boolean DEFAULT true NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_residue_notes_pkey" PRIMARY KEY (id)
);

CREATE SEQUENCE "intel_submit_labels_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "intel_submit_labels" (
  "id" bigint DEFAULT nextval('intel_submit_labels_id_seq'::regclass) NOT NULL,
  "channel_id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  "raw" text NOT NULL,
  "detected_kind" text DEFAULT ''::text NOT NULL,
  "detected_system_id" bigint DEFAULT 0 NOT NULL,
  "override_kind" text DEFAULT ''::text NOT NULL,
  "override_system_id" bigint DEFAULT 0 NOT NULL,
  "posted" integer DEFAULT 0 NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_submit_labels_pkey" PRIMARY KEY (id)
);
ALTER SEQUENCE "intel_submit_labels_id_seq" OWNED BY "intel_submit_labels"."id";

CREATE TABLE "intel_tokens" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "name" text NOT NULL,
  "prefix" text NOT NULL,
  "token_hash" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "last_used_at" timestamp with time zone,
  "public_key" text DEFAULT ''::text NOT NULL,
  "device" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "intel_tokens_pkey" PRIMARY KEY (id),
  CONSTRAINT "intel_tokens_token_hash_key" UNIQUE (token_hash)
);

CREATE TABLE "intel_watch" (
  "channel_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "note" text DEFAULT ''::text NOT NULL,
  "added_by" bigint DEFAULT 0 NOT NULL,
  "added_at" timestamp with time zone NOT NULL,
  CONSTRAINT "intel_watch_pkey" PRIMARY KEY (channel_id, character_id)
);

CREATE TABLE "item_names" (
  "item_id" bigint NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "item_names_pkey" PRIMARY KEY (item_id)
);

CREATE TABLE "job_manual_events" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "job_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "units" bigint DEFAULT 0 NOT NULL,
  "unit_price" double precision DEFAULT 0 NOT NULL,
  "transaction_id" bigint DEFAULT 0 NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "job_manual_events_pkey" PRIMARY KEY (id)
);

CREATE TABLE "job_order_watches" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "job_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "order_id" bigint NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "job_order_watches_pkey" PRIMARY KEY (id),
  CONSTRAINT "job_order_watches_pool_kind_pool_id_character_id_order_id_key" UNIQUE (pool_kind, pool_id, character_id, order_id)
);

CREATE TABLE "job_output_links" (
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "job_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "link_kind" text NOT NULL,
  "ref_id" bigint NOT NULL,
  "owner_id" bigint DEFAULT 0 NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "units" bigint NOT NULL,
  "revenue" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "job_output_links_pkey" PRIMARY KEY (pool_kind, pool_id, job_id, link_kind, ref_id)
);

CREATE TABLE "kill_archive_restore_state" (
  "id" integer DEFAULT 1 NOT NULL,
  "day" date,
  "done_at" timestamp with time zone,
  CONSTRAINT "kill_archive_restore_state_pkey" PRIMARY KEY (id),
  CONSTRAINT "kill_archive_restore_state_id_check" CHECK (id = 1)
);

CREATE TABLE "kill_attackers" (
  "killmail_id" bigint NOT NULL,
  "seq" integer NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  "faction_id" bigint DEFAULT 0 NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "weapon_type_id" bigint DEFAULT 0 NOT NULL,
  "damage_done" bigint DEFAULT 0 NOT NULL,
  "final_blow" boolean DEFAULT false NOT NULL,
  CONSTRAINT "kill_attackers_pkey" PRIMARY KEY (killmail_id, seq)
);

CREATE TABLE "kill_details" (
  "killmail_id" bigint NOT NULL,
  "payload" bytea NOT NULL,
  "stored_at" timestamp with time zone NOT NULL,
  CONSTRAINT "kill_details_pkey" PRIMARY KEY (killmail_id)
);

CREATE TABLE "kill_entity_daily" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "solo" bigint DEFAULT 0 NOT NULL,
  "losses" bigint DEFAULT 0 NOT NULL,
  "isk_killed" double precision DEFAULT 0 NOT NULL,
  "isk_lost" double precision DEFAULT 0 NOT NULL,
  "biggest_killmail_id" bigint DEFAULT 0 NOT NULL,
  "biggest_value" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_pkey" PRIMARY KEY (day, kind, entity_id)
);

CREATE TABLE "kill_entity_daily_rebuild" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "solo" bigint DEFAULT 0 NOT NULL,
  "losses" bigint DEFAULT 0 NOT NULL,
  "isk_killed" double precision DEFAULT 0 NOT NULL,
  "isk_lost" double precision DEFAULT 0 NOT NULL,
  "biggest_killmail_id" bigint DEFAULT 0 NOT NULL,
  "biggest_value" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_rebuild_pkey" PRIMARY KEY (day, kind, entity_id)
);

CREATE TABLE "kill_entity_daily_ships" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL,
  "flown" bigint DEFAULT 0 NOT NULL,
  "lost" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_ships_pkey" PRIMARY KEY (day, kind, entity_id, ship_type_id)
);

CREATE TABLE "kill_entity_daily_ships_rebuild" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL,
  "flown" bigint DEFAULT 0 NOT NULL,
  "lost" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_ships_rebuild_pkey" PRIMARY KEY (day, kind, entity_id, ship_type_id)
);

CREATE TABLE "kill_entity_daily_systems" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "events" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_systems_pkey" PRIMARY KEY (day, kind, entity_id, system_id)
);

CREATE TABLE "kill_entity_daily_systems_rebuild" (
  "day" date NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "events" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_daily_systems_rebuild_pkey" PRIMARY KEY (day, kind, entity_id, system_id)
);

CREATE TABLE "kill_entity_feed" (
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  "killmail_id" bigint NOT NULL,
  "solo" boolean DEFAULT false NOT NULL,
  "value" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_entity_feed_pkey" PRIMARY KEY (kind, entity_id, killmail_id)
);

CREATE TABLE "kill_feed_backfill_state" (
  "id" integer DEFAULT 1 NOT NULL,
  "cursor_time" timestamp with time zone DEFAULT '1970-01-01 00:00:00+00'::timestamp with time zone NOT NULL,
  "cursor_id" bigint DEFAULT 0 NOT NULL,
  "done_at" timestamp with time zone,
  CONSTRAINT "kill_feed_backfill_state_pkey" PRIMARY KEY (id),
  CONSTRAINT "kill_feed_backfill_state_id_check" CHECK (id = 1)
);

CREATE TABLE "kill_involvement" (
  "killmail_id" bigint NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_involvement_pkey" PRIMARY KEY (killmail_id, character_id, corporation_id, alliance_id)
);

CREATE TABLE "kill_leaders" (
  "period" text NOT NULL,
  "scope_kind" text NOT NULL,
  "scope_id" bigint NOT NULL,
  "board" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "solo" bigint DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  "rank_kills" integer NOT NULL,
  "rank_isk" integer NOT NULL,
  CONSTRAINT "kill_leaders_pkey" PRIMARY KEY (period, scope_kind, scope_id, board, entity_id)
);

CREATE TABLE "kill_leaders_att" (
  "killmail_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "alliance_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL
);

CREATE TABLE "kill_leaders_days" (
  "day" date NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "kill_leaders_days_pkey" PRIMARY KEY (day)
);

CREATE TABLE "kill_leaders_stage" (
  "period" text NOT NULL,
  "scope_kind" text NOT NULL,
  "scope_id" bigint NOT NULL,
  "board" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "solo" bigint DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  "rank_kills" integer NOT NULL,
  "rank_isk" integer NOT NULL,
  CONSTRAINT "kill_leaders_stage_pkey" PRIMARY KEY (period, scope_kind, scope_id, board, entity_id)
);

CREATE TABLE "kill_leaders_state" (
  "period" text NOT NULL,
  "since" timestamp with time zone NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_leaders_state_pkey" PRIMARY KEY (period)
);

CREATE TABLE "kill_leaders_totals" (
  "day" date NOT NULL,
  "board" smallint NOT NULL,
  "scope" smallint NOT NULL,
  "scope_id" bigint NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" integer DEFAULT 0 NOT NULL,
  "solo" integer DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_leaders_totals_pkey" PRIMARY KEY (day, board, scope, scope_id, entity_id)
);

CREATE TABLE "kill_leaders_totals_stage" (
  "day" date NOT NULL,
  "board" smallint NOT NULL,
  "scope" smallint NOT NULL,
  "scope_id" bigint NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" integer DEFAULT 0 NOT NULL,
  "solo" integer DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "kill_leaders_totals_stage_pkey" PRIMARY KEY (day, board, scope, scope_id, entity_id)
);

CREATE TABLE "kill_leaders_win" (
  "killmail_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL,
  "value" double precision NOT NULL,
  "solo" boolean NOT NULL,
  "v_character" bigint NOT NULL,
  "v_corporation" bigint NOT NULL,
  "v_alliance" bigint NOT NULL,
  CONSTRAINT "kill_leaders_win_pkey" PRIMARY KEY (killmail_id)
);

CREATE TABLE "kill_line_prices" (
  "killmail_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "unit_price" double precision NOT NULL,
  "tier" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "kill_line_prices_pkey" PRIMARY KEY (killmail_id, type_id)
);

CREATE TABLE "kill_stats_pending" (
  "killmail_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  CONSTRAINT "kill_stats_pending_pkey" PRIMARY KEY (killmail_id)
);

CREATE TABLE "kill_stats_rebuild_state" (
  "id" integer DEFAULT 1 NOT NULL,
  "cursor" bigint DEFAULT 0 NOT NULL,
  "started_at" timestamp with time zone,
  "done_at" timestamp with time zone,
  CONSTRAINT "kill_stats_rebuild_state_pkey" PRIMARY KEY (id),
  CONSTRAINT "kill_stats_rebuild_state_id_check" CHECK (id = 1)
);

CREATE TABLE "killboard_headline" (
  "id" integer NOT NULL,
  "kills_hour" bigint DEFAULT 0 NOT NULL,
  "kills_day" bigint DEFAULT 0 NOT NULL,
  "isk_day" double precision DEFAULT 0 NOT NULL,
  "biggest_killmail_id" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "killboard_headline_pkey" PRIMARY KEY (id)
);

CREATE TABLE "killboard_top" (
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "killboard_top_pkey" PRIMARY KEY (kind, entity_id)
);

CREATE TABLE "killfeed_state" (
  "id" integer DEFAULT 1 NOT NULL,
  "sequence" bigint NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "killfeed_state_pkey" PRIMARY KEY (id),
  CONSTRAINT "killfeed_state_id_check" CHECK (id = 1)
);

CREATE TABLE "killmail_details" (
  "killmail_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "hash" text NOT NULL,
  "payload" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  CONSTRAINT "killmail_details_pkey" PRIMARY KEY (killmail_id)
);

CREATE TABLE "kills" (
  "killmail_id" bigint NOT NULL,
  "hash" text DEFAULT ''::text NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  "system_id" bigint NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "location_id" bigint DEFAULT 0 NOT NULL,
  "victim_character_id" bigint DEFAULT 0 NOT NULL,
  "victim_corporation_id" bigint DEFAULT 0 NOT NULL,
  "victim_alliance_id" bigint DEFAULT 0 NOT NULL,
  "victim_faction_id" bigint DEFAULT 0 NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "damage_taken" bigint DEFAULT 0 NOT NULL,
  "attacker_count" integer DEFAULT 0 NOT NULL,
  "fb_character_id" bigint DEFAULT 0 NOT NULL,
  "fb_corporation_id" bigint DEFAULT 0 NOT NULL,
  "fb_alliance_id" bigint DEFAULT 0 NOT NULL,
  "fb_ship_type_id" bigint DEFAULT 0 NOT NULL,
  "npc" boolean DEFAULT false NOT NULL,
  "solo" boolean DEFAULT false NOT NULL,
  "awox" boolean DEFAULT false NOT NULL,
  "points" integer DEFAULT 0 NOT NULL,
  "value_zkill" double precision,
  "value_ours" double precision,
  "value_dropped_ours" double precision,
  "value_coverage" real,
  "priced_at" timestamp with time zone,
  "source" text NOT NULL,
  "public" boolean DEFAULT true NOT NULL,
  "ingested_at" timestamp with time zone NOT NULL,
  CONSTRAINT "kills_pkey" PRIMARY KEY (killmail_id)
);

CREATE TABLE "ledger_broker_alloc" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "entry_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "order_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "amount" double precision NOT NULL,
  CONSTRAINT "ledger_broker_alloc_pkey" PRIMARY KEY (owner_kind, owner_id, entry_id)
);

CREATE TABLE "ledger_contract_items" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "contract_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "quantity" bigint NOT NULL,
  "price_share" double precision NOT NULL,
  "split_by" text NOT NULL,
  CONSTRAINT "ledger_contract_items_pkey" PRIMARY KEY (owner_kind, owner_id, contract_id, type_id)
);

CREATE TABLE "ledger_cost_basis_manual" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "quantity" bigint NOT NULL,
  "unit_cost" double precision NOT NULL,
  "note" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "ledger_cost_basis_manual_pkey" PRIMARY KEY (id)
);

CREATE TABLE "ledger_holes" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "from_at" timestamp with time zone NOT NULL,
  "to_at" timestamp with time zone NOT NULL,
  CONSTRAINT "ledger_holes_pkey" PRIMARY KEY (owner_kind, owner_id, from_at)
);

CREATE TABLE "ledger_job_materials" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "job_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "unit_at_time" double precision DEFAULT 0 NOT NULL,
  "fifo_qty" bigint DEFAULT 0 NOT NULL,
  "fifo_cost" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "ledger_job_materials_pkey" PRIMARY KEY (owner_kind, owner_id, job_id, type_id)
);

CREATE TABLE "ledger_jobs" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "job_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "activity_id" bigint NOT NULL,
  "product_type_id" bigint NOT NULL,
  "units" bigint NOT NULL,
  "output_value" double precision DEFAULT 0 NOT NULL,
  "materials_cost" double precision DEFAULT 0 NOT NULL,
  "priced" boolean DEFAULT false NOT NULL,
  "blueprint_type_id" bigint DEFAULT 0 NOT NULL,
  "runs" bigint DEFAULT 0 NOT NULL,
  "me" bigint DEFAULT 0 NOT NULL,
  "me_source" text DEFAULT ''::text NOT NULL,
  "material_bonus" double precision DEFAULT 0 NOT NULL,
  "bonus_source" text DEFAULT 'none_assumed'::text NOT NULL,
  "facility_id" bigint DEFAULT 0 NOT NULL,
  "installed_at" timestamp with time zone,
  "job_cost" double precision DEFAULT 0 NOT NULL,
  "eiv" double precision DEFAULT 0 NOT NULL,
  "price_region" bigint DEFAULT 0 NOT NULL,
  "inputs_at_time" double precision DEFAULT 0 NOT NULL,
  "inputs_source" text DEFAULT ''::text NOT NULL,
  "duration_seconds" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "ledger_jobs_pkey" PRIMARY KEY (owner_kind, owner_id, job_id)
);

CREATE TABLE "ledger_journal" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "entry_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "ref_type" text NOT NULL,
  "activity" text NOT NULL,
  "amount" double precision NOT NULL,
  "first_party_id" bigint DEFAULT 0 NOT NULL,
  "second_party_id" bigint DEFAULT 0 NOT NULL,
  "context_id" bigint DEFAULT 0 NOT NULL,
  "context_type" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "ledger_journal_pkey" PRIMARY KEY (owner_kind, owner_id, entry_id)
);

CREATE TABLE "ledger_order_issues" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "order_id" bigint NOT NULL,
  "issued" timestamp with time zone NOT NULL,
  "type_id" bigint NOT NULL,
  CONSTRAINT "ledger_order_issues_pkey" PRIMARY KEY (owner_kind, owner_id, order_id, issued)
);

CREATE TABLE "ledger_pool_state" (
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "members" text NOT NULL,
  "folded_at" timestamp with time zone NOT NULL,
  "refolded_at" timestamp with time zone NOT NULL,
  "refold_reason" text NOT NULL,
  CONSTRAINT "ledger_pool_state_pkey" PRIMARY KEY (pool_kind, pool_id)
);

CREATE TABLE "ledger_sale_tax" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "transaction_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "tax" double precision NOT NULL,
  "paired" boolean NOT NULL,
  CONSTRAINT "ledger_sale_tax_pkey" PRIMARY KEY (owner_kind, owner_id, transaction_id)
);

CREATE TABLE "ledger_state" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "journal_at" timestamp with time zone,
  "txns_at" timestamp with time zone,
  "jobs_at" timestamp with time zone,
  "journal_hash" text DEFAULT ''::text NOT NULL,
  "txns_hash" text DEFAULT ''::text NOT NULL,
  "jobs_hash" text DEFAULT ''::text NOT NULL,
  "folded_at" timestamp with time zone,
  CONSTRAINT "ledger_state_pkey" PRIMARY KEY (owner_kind, owner_id)
);

CREATE TABLE "ledger_txns" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "transaction_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "unit_price" double precision NOT NULL,
  "is_buy" boolean NOT NULL,
  "location_id" bigint DEFAULT 0 NOT NULL,
  "journal_ref_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "ledger_txns_pkey" PRIMARY KEY (owner_kind, owner_id, transaction_id)
);

CREATE TABLE "local_fittings" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "items_json" text DEFAULT '{}'::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "is_public" boolean DEFAULT false NOT NULL,
  "is_draft" boolean DEFAULT false NOT NULL,
  "view_count" bigint DEFAULT 0 NOT NULL,
  "total_price" double precision DEFAULT 0 NOT NULL,
  "rating_count" bigint DEFAULT 0 NOT NULL,
  "rating_sum" bigint DEFAULT 0 NOT NULL,
  "share_token" text DEFAULT ''::text NOT NULL,
  "is_anonymous" boolean DEFAULT false NOT NULL,
  "last_viewed_at" timestamp with time zone,
  CONSTRAINT "local_fittings_pkey" PRIMARY KEY (id)
);

CREATE TABLE "lp_balance_samples" (
  "character_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "sampled_at" timestamp with time zone NOT NULL,
  "points" bigint NOT NULL,
  CONSTRAINT "lp_balance_samples_pkey" PRIMARY KEY (character_id, corporation_id, sampled_at)
);

CREATE TABLE "lp_offer_requirements" (
  "corporation_id" bigint NOT NULL,
  "offer_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint DEFAULT 1 NOT NULL,
  CONSTRAINT "lp_offer_requirements_pkey" PRIMARY KEY (corporation_id, offer_id, type_id)
);

CREATE TABLE "lp_offer_values" (
  "region_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "offer_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "lp_cost" bigint NOT NULL,
  "isk_cost" double precision NOT NULL,
  "required_cost" double precision DEFAULT 0 NOT NULL,
  "unit_sell" double precision DEFAULT 0 NOT NULL,
  "unit_buy" double precision DEFAULT 0 NOT NULL,
  "isk_per_lp_sell" double precision,
  "isk_per_lp_buy" double precision,
  "unpriced_reason" text DEFAULT ''::text NOT NULL,
  "daily_volume" double precision DEFAULT 0 NOT NULL,
  "sell_chg_7d" double precision,
  "volatility_30d" double precision,
  "prices_at" timestamp with time zone,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "lp_offer_values_pkey" PRIMARY KEY (region_id, corporation_id, offer_id)
);

CREATE TABLE "lp_offers" (
  "corporation_id" bigint NOT NULL,
  "offer_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint DEFAULT 1 NOT NULL,
  "lp_cost" bigint DEFAULT 0 NOT NULL,
  "isk_cost" double precision DEFAULT 0 NOT NULL,
  "ak_cost" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "lp_offers_pkey" PRIMARY KEY (corporation_id, offer_id)
);

CREATE TABLE "lp_purchases" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "character_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "from_at" timestamp with time zone NOT NULL,
  "to_at" timestamp with time zone NOT NULL,
  "lp_spent" bigint NOT NULL,
  "isk_paid" double precision DEFAULT 0 NOT NULL,
  "tier" text NOT NULL,
  "offer_id" bigint DEFAULT 0 NOT NULL,
  "quantity" bigint DEFAULT 0 NOT NULL,
  "product_type_id" bigint DEFAULT 0 NOT NULL,
  "units" bigint DEFAULT 0 NOT NULL,
  "req_value" double precision DEFAULT 0 NOT NULL,
  "candidates" text DEFAULT ''::text NOT NULL,
  "journal_isk" double precision DEFAULT 0 NOT NULL,
  "assets_before" bigint DEFAULT 0 NOT NULL,
  "assets_as_of" timestamp with time zone,
  "checked" boolean DEFAULT false NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "lp_purchases_pkey" PRIMARY KEY (id),
  CONSTRAINT "lp_purchases_bracket_offer_key" UNIQUE (character_id, corporation_id, to_at, offer_id)
);

CREATE TABLE "lp_sale_links" (
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "purchase_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "owner_id" bigint NOT NULL,
  "transaction_id" bigint NOT NULL,
  "at" timestamp with time zone NOT NULL,
  "units" bigint NOT NULL,
  "revenue" double precision NOT NULL,
  "cost" double precision NOT NULL,
  CONSTRAINT "lp_sale_links_pkey" PRIMARY KEY (pool_kind, pool_id, purchase_id, transaction_id)
);

CREATE TABLE "lp_store_corps" (
  "corporation_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "offer_count" bigint DEFAULT 0 NOT NULL,
  "fetched_at" timestamp with time zone,
  CONSTRAINT "lp_store_corps_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "lp_store_summary" (
  "pool_kind" text NOT NULL,
  "pool_id" bigint NOT NULL,
  "corporation_id" bigint NOT NULL,
  "lp_earned" bigint DEFAULT 0 NOT NULL,
  "lp_corroborated" bigint DEFAULT 0 NOT NULL,
  "lp_inferred" bigint DEFAULT 0 NOT NULL,
  "lp_ambiguous" bigint DEFAULT 0 NOT NULL,
  "lp_unexplained" bigint DEFAULT 0 NOT NULL,
  "isk_paid" double precision DEFAULT 0 NOT NULL,
  "units_acquired" bigint DEFAULT 0 NOT NULL,
  "units_sold" bigint DEFAULT 0 NOT NULL,
  "revenue" double precision DEFAULT 0 NOT NULL,
  "tax" double precision DEFAULT 0 NOT NULL,
  "sold_cost" double precision DEFAULT 0 NOT NULL,
  "lp_sold" double precision DEFAULT 0 NOT NULL,
  "unsold_value" double precision DEFAULT 0 NOT NULL,
  "unsold_priced" boolean DEFAULT true NOT NULL,
  "folded_at" timestamp with time zone NOT NULL,
  CONSTRAINT "lp_store_summary_pkey" PRIMARY KEY (pool_kind, pool_id, corporation_id)
);

CREATE TABLE "map_layers" (
  "id" integer DEFAULT 1 NOT NULL,
  "sources" text NOT NULL,
  "etag" text NOT NULL,
  "payload" bytea NOT NULL,
  "built_at" timestamp with time zone NOT NULL,
  CONSTRAINT "map_layers_pkey" PRIMARY KEY (id),
  CONSTRAINT "map_layers_id_check" CHECK (id = 1)
);

CREATE TABLE "map_universe" (
  "id" integer DEFAULT 1 NOT NULL,
  "version" integer NOT NULL,
  "etag" text NOT NULL,
  "payload" bytea NOT NULL,
  "systems" integer DEFAULT 0 NOT NULL,
  "built_at" timestamp with time zone NOT NULL,
  CONSTRAINT "map_universe_pkey" PRIMARY KEY (id),
  CONSTRAINT "map_universe_id_check" CHECK (id = 1)
);

CREATE TABLE "market_basket_item_stats" (
  "basket_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "priced" boolean NOT NULL,
  "unit" double precision DEFAULT 0 NOT NULL,
  "value" double precision DEFAULT 0 NOT NULL,
  "share_pct" double precision DEFAULT 0 NOT NULL,
  "chg_1d" double precision,
  "chg_7d" double precision,
  "chg_30d" double precision,
  "impact_1d" double precision,
  "impact_7d" double precision,
  "impact_30d" double precision,
  CONSTRAINT "market_basket_item_stats_pkey" PRIMARY KEY (basket_id, type_id)
);

CREATE TABLE "market_basket_items" (
  "basket_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint DEFAULT 1 NOT NULL,
  CONSTRAINT "market_basket_items_pkey" PRIMARY KEY (basket_id, type_id)
);

CREATE TABLE "market_basket_summary" (
  "basket_id" bigint NOT NULL,
  "value_sell" double precision DEFAULT 0 NOT NULL,
  "value_buy" double precision DEFAULT 0 NOT NULL,
  "priced_items" bigint DEFAULT 0 NOT NULL,
  "item_count" bigint DEFAULT 0 NOT NULL,
  "chg_1d" double precision,
  "chg_7d" double precision,
  "chg_30d" double precision,
  "delta_1d" double precision,
  "delta_7d" double precision,
  "delta_30d" double precision,
  "line_30d" text DEFAULT ''::text NOT NULL,
  "line_dir" text DEFAULT ''::text NOT NULL,
  "spark_30d" text DEFAULT ''::text NOT NULL,
  "low_30d" double precision DEFAULT 0 NOT NULL,
  "high_30d" double precision DEFAULT 0 NOT NULL,
  "mean_30d" double precision DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_basket_summary_pkey" PRIMARY KEY (basket_id)
);

CREATE TABLE "market_basket_type_values_daily" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "day" text NOT NULL,
  "unit_sell" double precision,
  "unit_buy" double precision,
  CONSTRAINT "market_basket_type_values_daily_pkey" PRIMARY KEY (region_id, type_id, day)
);

CREATE TABLE "market_basket_values_daily" (
  "basket_id" bigint NOT NULL,
  "day" text NOT NULL,
  "value_sell" double precision DEFAULT 0 NOT NULL,
  "value_buy" double precision DEFAULT 0 NOT NULL,
  "priced_items" bigint DEFAULT 0 NOT NULL,
  "item_count" bigint DEFAULT 0 NOT NULL,
  "house" boolean DEFAULT false NOT NULL,
  CONSTRAINT "market_basket_values_daily_pkey" PRIMARY KEY (basket_id, day)
);

CREATE TABLE "market_baskets" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "user_id" bigint,
  "preset_key" text DEFAULT ''::text NOT NULL,
  "name" text NOT NULL,
  "region_id" bigint DEFAULT 10000002 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "market_baskets_pkey" PRIMARY KEY (id)
);

CREATE TABLE "market_best_beats" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "location_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "is_buy_order" bigint DEFAULT 0 NOT NULL,
  "at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "market_best_beats_pkey" PRIMARY KEY (id)
);

CREATE TABLE "market_blueprint_prices" (
  "type_id" bigint NOT NULL,
  "is_copy" boolean NOT NULL,
  "runs" integer NOT NULL,
  "me" smallint NOT NULL,
  "te" smallint NOT NULL,
  "price" double precision NOT NULL,
  "samples" bigint NOT NULL,
  "evidence" text NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_blueprint_prices_pkey" PRIMARY KEY (type_id, is_copy, runs, me, te)
);

CREATE TABLE "market_book_orders" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "is_buy_order" bigint DEFAULT 0 NOT NULL,
  "rank" bigint DEFAULT 0 NOT NULL,
  "price" double precision DEFAULT 0 NOT NULL,
  "volume_remain" bigint DEFAULT 0 NOT NULL,
  "location_id" bigint DEFAULT 0 NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "min_volume" bigint DEFAULT 1 NOT NULL,
  "order_range" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "market_book_orders_pkey" PRIMARY KEY (region_id, type_id, is_buy_order, rank)
);

CREATE TABLE "market_changes" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "day" text NOT NULL,
  "kind" text NOT NULL,
  "before" double precision NOT NULL,
  "after" double precision NOT NULL,
  "pct" double precision NOT NULL,
  "detected_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_changes_pkey" PRIMARY KEY (region_id, type_id, day, kind)
);

CREATE TABLE "market_fetch_state" (
  "kind" text NOT NULL,
  "state" text NOT NULL,
  "detail" text DEFAULT ''::text NOT NULL,
  "attempted_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_fetch_state_pkey" PRIMARY KEY (kind)
);

CREATE TABLE "market_history" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "date" text NOT NULL,
  "average" double precision DEFAULT 0 NOT NULL,
  "highest" double precision DEFAULT 0 NOT NULL,
  "lowest" double precision DEFAULT 0 NOT NULL,
  "volume" bigint DEFAULT 0 NOT NULL,
  "order_count" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "market_history_pkey" PRIMARY KEY (region_id, type_id, date)
);

CREATE TABLE "market_history_anchors" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "h_sell" double precision NOT NULL,
  "h_buy" double precision NOT NULL,
  "h_mid" double precision NOT NULL,
  "mad_log_sell" double precision NOT NULL,
  "mad_log_buy" double precision NOT NULL,
  "daily_volume_14d" double precision NOT NULL,
  "flow_alpha" double precision NOT NULL,
  "recent_high_2d" double precision DEFAULT 0 NOT NULL,
  "recent_low_2d" double precision DEFAULT 0 NOT NULL,
  "last_history_date" date NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "trade_pos" double precision DEFAULT 0.5 NOT NULL,
  CONSTRAINT "market_history_anchors_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_history_untradable" (
  "type_id" bigint NOT NULL,
  "published" bigint DEFAULT 0 NOT NULL,
  "market_group_id" bigint DEFAULT 0 NOT NULL,
  "detail" text DEFAULT ''::text NOT NULL,
  "marked_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "market_history_untradable_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "market_history_wants" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "last_requested_at" timestamp with time zone NOT NULL,
  "priority" bigint DEFAULT 3 NOT NULL,
  CONSTRAINT "market_history_wants_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_item_price_daily" (
  "price_date" date NOT NULL,
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "buy" double precision NOT NULL,
  "sell" double precision NOT NULL,
  "mark" double precision NOT NULL,
  "h_mid" double precision NOT NULL,
  "flow_alpha" double precision NOT NULL,
  "daily_volume" double precision NOT NULL,
  "confidence" text NOT NULL,
  "source" text NOT NULL,
  CONSTRAINT "market_item_price_daily_pkey" PRIMARY KEY (region_id, type_id, price_date)
);

CREATE TABLE "market_item_prices" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "buy" double precision NOT NULL,
  "sell" double precision NOT NULL,
  "mark" double precision NOT NULL,
  "raw_best_buy" double precision NOT NULL,
  "raw_best_sell" double precision NOT NULL,
  "h_sell" double precision NOT NULL,
  "h_buy" double precision NOT NULL,
  "h_mid" double precision NOT NULL,
  "flow_alpha" double precision NOT NULL,
  "sell_trust" double precision NOT NULL,
  "buy_trust" double precision NOT NULL,
  "sell_near_orders" integer NOT NULL,
  "buy_near_orders" integer NOT NULL,
  "daily_volume_14d" double precision NOT NULL,
  "confidence" text NOT NULL,
  "source" text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "ask_best" double precision DEFAULT 0 NOT NULL,
  "bid_best" double precision DEFAULT 0 NOT NULL,
  "ask" double precision DEFAULT 0 NOT NULL,
  "bid" double precision DEFAULT 0 NOT NULL,
  "ask_near_vol" bigint DEFAULT 0 NOT NULL,
  "bid_near_vol" bigint DEFAULT 0 NOT NULL,
  "ask_near_orders" integer DEFAULT 0 NOT NULL,
  "bid_near_orders" integer DEFAULT 0 NOT NULL,
  "no_market" boolean DEFAULT false NOT NULL,
  "seeded" boolean DEFAULT false NOT NULL,
  "mark_unconstrained" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "market_item_prices_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_movers_ranked" (
  "region_id" bigint NOT NULL,
  "sort_by" text NOT NULL,
  "mode" text NOT NULL,
  "period" integer NOT NULL,
  "rank" integer NOT NULL,
  "type_id" bigint NOT NULL,
  "score" double precision NOT NULL,
  "isk_traded_7d" double precision DEFAULT 0 NOT NULL,
  "avg_orders_7d" double precision DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_movers_ranked_pkey" PRIMARY KEY (region_id, sort_by, mode, period, rank)
);

CREATE TABLE "market_movers_stamps" (
  "region_id" bigint NOT NULL,
  "ranked_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_movers_stamps_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "market_region_stats" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "best_sell" double precision DEFAULT 0 NOT NULL,
  "best_buy" double precision DEFAULT 0 NOT NULL,
  "sell_orders" bigint DEFAULT 0 NOT NULL,
  "buy_orders" bigint DEFAULT 0 NOT NULL,
  "sell_volume" bigint DEFAULT 0 NOT NULL,
  "buy_volume" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  "avg_daily_volume" double precision DEFAULT 0 NOT NULL,
  "volatility_30d" double precision,
  "history_days" bigint DEFAULT 0 NOT NULL,
  "avg_daily_volume_30d" double precision DEFAULT 0 NOT NULL,
  "sell_spark_30d" text DEFAULT ''::text NOT NULL,
  "sell_low_30d" double precision DEFAULT 0 NOT NULL,
  "sell_high_30d" double precision DEFAULT 0 NOT NULL,
  "sell_mean_30d" double precision DEFAULT 0 NOT NULL,
  "swept_at" timestamp with time zone DEFAULT '1970-01-01 00:00:00+00'::timestamp with time zone NOT NULL,
  "sell_median_7d" double precision DEFAULT 0 NOT NULL,
  "sell_median_30d" double precision DEFAULT 0 NOT NULL,
  "mover_hold_days" bigint DEFAULT 0 NOT NULL,
  "isk_traded_7d" double precision DEFAULT 0 NOT NULL,
  "avg_orders_7d" double precision DEFAULT 0 NOT NULL,
  "avg_vol_7d" double precision DEFAULT 0 NOT NULL,
  "avg_vol_30d" double precision DEFAULT 0 NOT NULL,
  "isk_move_7d" double precision DEFAULT 0 NOT NULL,
  "daily_spread_profit" double precision DEFAULT 0 NOT NULL,
  "spread_pct" double precision,
  "spread_widened" boolean DEFAULT false NOT NULL,
  "confirmed_hubs" bigint DEFAULT 0 NOT NULL,
  "traded_avg_30d" double precision DEFAULT 0 NOT NULL,
  "traded_avg_prev7d" double precision DEFAULT 0 NOT NULL,
  "worth" double precision GENERATED ALWAYS AS (
CASE
    WHEN ((avg_vol_7d > (0)::double precision) AND (isk_traded_7d > (0)::double precision)) THEN LEAST(GREATEST((isk_traded_7d / avg_vol_7d),
    CASE
        WHEN (best_buy > (0)::double precision) THEN best_buy
        ELSE (0)::double precision
    END),
    CASE
        WHEN (best_sell > (0)::double precision) THEN best_sell
        ELSE 'Infinity'::double precision
    END)
    ELSE NULL::double precision
END) STORED,
  "sell_far" smallint DEFAULT 0 NOT NULL,
  "buy_far" smallint DEFAULT 0 NOT NULL,
  "sell_expect_lo" double precision DEFAULT 0 NOT NULL,
  "sell_expect_hi" double precision DEFAULT 0 NOT NULL,
  "buy_expect_lo" double precision DEFAULT 0 NOT NULL,
  "buy_expect_hi" double precision DEFAULT 0 NOT NULL,
  "traded_avg_7d" double precision DEFAULT 0 NOT NULL,
  "ma_trend_pct" double precision,
  CONSTRAINT "market_region_stats_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_region_stats_daily" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "day" text NOT NULL,
  "best_sell" double precision DEFAULT 0 NOT NULL,
  "best_buy" double precision DEFAULT 0 NOT NULL,
  "sell_orders" bigint DEFAULT 0 NOT NULL,
  "buy_orders" bigint DEFAULT 0 NOT NULL,
  "sell_volume" bigint DEFAULT 0 NOT NULL,
  "buy_volume" bigint DEFAULT 0 NOT NULL,
  "mark" double precision DEFAULT 0 NOT NULL,
  "ask_best" double precision DEFAULT 0 NOT NULL,
  "bid_best" double precision DEFAULT 0 NOT NULL,
  "mark_unconstrained" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "market_region_stats_daily_pkey" PRIMARY KEY (region_id, type_id, day)
);

CREATE TABLE "market_region_sweeps" (
  "region_id" bigint NOT NULL,
  "swept_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_region_sweeps_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "market_sector_heat" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "sector" text NOT NULL,
  "rank" integer NOT NULL,
  "mark" double precision NOT NULL,
  "best_sell" double precision DEFAULT 0 NOT NULL,
  "best_buy" double precision DEFAULT 0 NOT NULL,
  "chg_1d" double precision,
  "chg_7d" double precision,
  "chg_30d" double precision,
  "vwap_30d" double precision DEFAULT 0 NOT NULL,
  "volatility_30d" double precision,
  "sigma_1d" double precision,
  "isk_traded_7d" double precision DEFAULT 0 NOT NULL,
  "depth_isk" double precision DEFAULT 0 NOT NULL,
  "supply_down" boolean DEFAULT false NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_sector_heat_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_station_heat" (
  "location_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "is_buy_order" bigint DEFAULT 0 NOT NULL,
  "beats_12h" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "market_station_heat_pkey" PRIMARY KEY (location_id, type_id, is_buy_order)
);

CREATE TABLE "market_station_leaderboard" (
  "region_id" bigint NOT NULL,
  "location_id" bigint NOT NULL,
  "sell_orders" bigint DEFAULT 0 NOT NULL,
  "buy_orders" bigint DEFAULT 0 NOT NULL,
  "sell_value" double precision DEFAULT 0 NOT NULL,
  "buy_value" double precision DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  "open_orders" bigint DEFAULT 0 NOT NULL,
  "open_value" double precision DEFAULT 0 NOT NULL,
  "trade_worth" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "market_station_leaderboard_pkey" PRIMARY KEY (region_id, location_id)
);

CREATE TABLE "market_station_stats" (
  "location_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "best_sell" double precision DEFAULT 0 NOT NULL,
  "best_buy" double precision DEFAULT 0 NOT NULL,
  "sell_orders" bigint DEFAULT 0 NOT NULL,
  "buy_orders" bigint DEFAULT 0 NOT NULL,
  "sell_volume" bigint DEFAULT 0 NOT NULL,
  "buy_volume" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_station_stats_pkey" PRIMARY KEY (location_id, type_id)
);

CREATE TABLE "market_stats_fallback" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "median_sell" double precision DEFAULT 0 NOT NULL,
  "fivepct_sell" double precision DEFAULT 0 NOT NULL,
  "median_buy" double precision DEFAULT 0 NOT NULL,
  "fivepct_buy" double precision DEFAULT 0 NOT NULL,
  "sell_orders" bigint DEFAULT 0 NOT NULL,
  "buy_orders" bigint DEFAULT 0 NOT NULL,
  "sell_volume" double precision DEFAULT 0 NOT NULL,
  "buy_volume" double precision DEFAULT 0 NOT NULL,
  "source" text DEFAULT 'fuzzwork'::text NOT NULL,
  "orderset_id" bigint NOT NULL,
  "source_asof" timestamp with time zone NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "wavg_sell" double precision DEFAULT 0 NOT NULL,
  "min_sell" double precision DEFAULT 0 NOT NULL,
  "max_sell" double precision DEFAULT 0 NOT NULL,
  "stddev_sell" double precision DEFAULT 0 NOT NULL,
  "wavg_buy" double precision DEFAULT 0 NOT NULL,
  "min_buy" double precision DEFAULT 0 NOT NULL,
  "max_buy" double precision DEFAULT 0 NOT NULL,
  "stddev_buy" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "market_stats_fallback_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_stats_fallback_meta" (
  "id" integer NOT NULL,
  "orderset_id" bigint DEFAULT 0 NOT NULL,
  "fetched_at" timestamp with time zone,
  "row_count" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "market_stats_fallback_meta_pkey" PRIMARY KEY (id)
);

CREATE TABLE "market_sweep_orders" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "is_buy_order" bigint DEFAULT 0 NOT NULL,
  "price" double precision DEFAULT 0 NOT NULL,
  "volume_remain" bigint DEFAULT 0 NOT NULL,
  "location_id" bigint DEFAULT 0 NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL
);

CREATE TABLE "market_sweep_state" (
  "region_id" bigint NOT NULL,
  "next_page" bigint DEFAULT 1 NOT NULL,
  "pages_total" bigint DEFAULT 0 NOT NULL,
  "started_at" timestamp with time zone NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "market_sweep_state_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "market_value_moves" (
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "chg_1d" double precision,
  "chg_7d" double precision,
  "chg_30d" double precision,
  "swing_30d" double precision,
  "spark_30d" text DEFAULT ''::text NOT NULL,
  "low_30d" double precision DEFAULT 0 NOT NULL,
  "high_30d" double precision DEFAULT 0 NOT NULL,
  "mean_30d" double precision DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "ask_chg_1d" double precision,
  "ask_chg_7d" double precision,
  "ask_chg_30d" double precision,
  "bid_chg_1d" double precision,
  "bid_chg_7d" double precision,
  "bid_chg_30d" double precision,
  "signal" text DEFAULT ''::text NOT NULL,
  "vs_value_pct" double precision,
  "value_band" double precision,
  CONSTRAINT "market_value_moves_pkey" PRIMARY KEY (region_id, type_id)
);

CREATE TABLE "market_watchlist" (
  "user_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "region_id" bigint DEFAULT 10000002 NOT NULL,
  "threshold_pct" double precision DEFAULT 5 NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "alert_at" timestamp with time zone,
  "alert_dir" smallint DEFAULT 0 NOT NULL,
  "alert_price" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "market_watchlist_pkey" PRIMARY KEY (user_id, type_id, region_id)
);

CREATE TABLE "market_watchlist_baskets" (
  "user_id" bigint NOT NULL,
  "basket_id" bigint NOT NULL,
  "threshold_pct" double precision DEFAULT 5 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "market_watchlist_baskets_pkey" PRIMARY KEY (user_id, basket_id)
);

CREATE TABLE "notification_seen" (
  "user_id" bigint NOT NULL,
  "event_key" text NOT NULL,
  "seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "notification_seen_pkey" PRIMARY KEY (user_id, event_key)
);

CREATE TABLE "notifications" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "kind" text NOT NULL,
  "title" text NOT NULL,
  "url" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "read_at" timestamp with time zone,
  CONSTRAINT "notifications_pkey" PRIMARY KEY (id)
);

CREATE TABLE "op_access_rules" (
  "op_id" bigint NOT NULL,
  "action" text NOT NULL,
  "rule_kind" text NOT NULL,
  "rule_ref" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "op_access_rules_pkey" PRIMARY KEY (op_id, action, rule_kind, rule_ref),
  CONSTRAINT "op_access_rules_action_check" CHECK (action = ANY (ARRAY['view'::text, 'join'::text]))
);

CREATE TABLE "op_attendance" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "source" text NOT NULL,
  "first_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  "wing_id" bigint DEFAULT 0 NOT NULL,
  "squad_id" bigint DEFAULT 0 NOT NULL,
  "fleet_position" text DEFAULT ''::text NOT NULL,
  "solar_system_id" bigint DEFAULT 0 NOT NULL,
  "suggested_role" text DEFAULT ''::text NOT NULL,
  "first_fleet_at" timestamp with time zone,
  CONSTRAINT "op_attendance_pkey" PRIMARY KEY (op_id, character_id)
);

CREATE TABLE "op_battle_consent" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "user_id" bigint NOT NULL,
  "consented_at" timestamp with time zone NOT NULL,
  CONSTRAINT "op_battle_consent_pkey" PRIMARY KEY (op_id, character_id)
);

CREATE TABLE "op_commanders" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "role" text DEFAULT 'co_fc'::text NOT NULL,
  "added_by" bigint DEFAULT 0 NOT NULL,
  "added_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "op_commanders_pkey" PRIMARY KEY (op_id, character_id),
  CONSTRAINT "op_commanders_role_check" CHECK (role = 'co_fc'::text)
);

CREATE TABLE "op_composition" (
  "op_id" bigint NOT NULL,
  "payload" text NOT NULL,
  "revision" bigint DEFAULT 1 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "op_composition_pkey" PRIMARY KEY (op_id)
);

CREATE TABLE "op_invites" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "queued_by" bigint NOT NULL,
  "queued_at" timestamp with time zone NOT NULL,
  "sent_at" timestamp with time zone,
  "failed_at" timestamp with time zone,
  "error" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "op_invites_pkey" PRIMARY KEY (op_id, character_id)
);

CREATE TABLE "op_member_tags" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "kind" text DEFAULT 'tag'::text NOT NULL,
  "tag" text NOT NULL,
  "set_by" bigint DEFAULT 0 NOT NULL,
  "set_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "op_member_tags_pkey" PRIMARY KEY (op_id, character_id, kind, tag),
  CONSTRAINT "op_member_tags_kind_check" CHECK (kind = ANY (ARRAY['role'::text, 'tag'::text])),
  CONSTRAINT "op_member_tags_tag_check" CHECK (char_length(tag) >= 1 AND char_length(tag) <= 24)
);

CREATE TABLE "op_signups" (
  "op_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "user_id" bigint,
  "response" text NOT NULL,
  "ship" text DEFAULT ''::text NOT NULL,
  "fleet_role" text DEFAULT ''::text NOT NULL,
  "note" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "ready_at" timestamp with time zone,
  CONSTRAINT "op_signups_pkey" PRIMARY KEY (op_id, character_id)
);

CREATE TABLE "ops" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "corporation_id" bigint NOT NULL,
  "title" text NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "starts_at" timestamp with time zone NOT NULL,
  "duration_minutes" bigint DEFAULT 60 NOT NULL,
  "doctrine" text DEFAULT ''::text NOT NULL,
  "form_up" text DEFAULT ''::text NOT NULL,
  "fc_character_id" bigint DEFAULT 0 NOT NULL,
  "created_by_character" bigint DEFAULT 0 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "cancelled_at" timestamp with time zone,
  "capture_status" text DEFAULT ''::text NOT NULL,
  "capture_checked_at" timestamp with time zone,
  "discord_announced_at" timestamp with time zone,
  "doctrine_id" bigint DEFAULT 0 NOT NULL,
  "owner_kind" text DEFAULT 'corporation'::text NOT NULL,
  "owner_id" bigint DEFAULT 0 NOT NULL,
  "fleet_type" text DEFAULT 'corporation'::text NOT NULL,
  "visibility" text DEFAULT 'restricted'::text NOT NULL,
  "join_gate" text DEFAULT 'rule'::text NOT NULL,
  "share_token" text,
  "roster_public" boolean DEFAULT false NOT NULL,
  "coming_count" integer DEFAULT 0 NOT NULL,
  "maybe_count" integer DEFAULT 0 NOT NULL,
  "doctrine_mode" text DEFAULT 'none'::text NOT NULL,
  "doctrine_snapshot" text,
  "doctrine_snapshot_ships" bigint[] DEFAULT '{}'::bigint[] NOT NULL,
  "doctrine_snapshot_at" timestamp with time zone,
  "capture_boss_id" bigint DEFAULT 0 NOT NULL,
  "capture_detail" text DEFAULT ''::text NOT NULL,
  "srp_policy_id" bigint,
  "sign_in" text DEFAULT 'none'::text NOT NULL,
  CONSTRAINT "ops_pkey" PRIMARY KEY (id),
  CONSTRAINT "ops_doctrine_mode_check" CHECK (doctrine_mode = ANY (ARRAY['none'::text, 'suggested'::text, 'required'::text])),
  CONSTRAINT "ops_fleet_type_check" CHECK (fleet_type = ANY (ARRAY['npsi'::text, 'corporation'::text, 'alliance'::text, 'community'::text, 'custom'::text])),
  CONSTRAINT "ops_join_gate_check" CHECK (join_gate = ANY (ARRAY['anyone'::text, 'verified'::text, 'account'::text, 'rule'::text])),
  CONSTRAINT "ops_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text])),
  CONSTRAINT "ops_owner_matches_corporation" CHECK (owner_kind = 'corporation'::text OR corporation_id = 0 AND owner_id <> 0),
  CONSTRAINT "ops_sign_in_check" CHECK (sign_in = ANY (ARRAY['none'::text, 'eve'::text, 'scopes'::text])),
  CONSTRAINT "ops_visibility_check" CHECK (visibility = ANY (ARRAY['public'::text, 'unlisted'::text, 'restricted'::text]))
);

CREATE TABLE "order_health" (
  "character_id" bigint NOT NULL,
  "order_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "location_id" bigint NOT NULL,
  "my_price" double precision NOT NULL,
  "station_best" double precision DEFAULT 0 NOT NULL,
  "region_best" double precision DEFAULT 0 NOT NULL,
  "status" text NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "order_health_pkey" PRIMARY KEY (character_id, order_id)
);

CREATE TABLE "order_lifecycle" (
  "id" bigint GENERATED ALWAYS AS IDENTITY,
  "character_id" bigint NOT NULL,
  "order_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "location_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "is_buy_order" bigint DEFAULT 0 NOT NULL,
  "listed_price" double precision DEFAULT 0 NOT NULL,
  "volume_total" bigint DEFAULT 0 NOT NULL,
  "volume_remain_last" bigint DEFAULT 0 NOT NULL,
  "first_seen_at" timestamp with time zone NOT NULL,
  "last_seen_at" timestamp with time zone NOT NULL,
  "closed_at" timestamp with time zone,
  "close_kind" text DEFAULT ''::text NOT NULL,
  "outbid_events" bigint DEFAULT 0 NOT NULL,
  "beaten_now" bigint DEFAULT 0 NOT NULL,
  "beaten_at" timestamp with time zone,
  "beating_price" double precision DEFAULT 0 NOT NULL,
  "beating_volume" bigint DEFAULT 0 NOT NULL,
  "suggested_price" double precision DEFAULT 0 NOT NULL,
  "unit_cost" double precision DEFAULT 0 NOT NULL,
  "margin_pct" double precision,
  "tax_rate" double precision DEFAULT 0 NOT NULL,
  "beaten_checked" timestamp with time zone,
  CONSTRAINT "order_lifecycle_pkey" PRIMARY KEY (character_id, order_id)
);

CREATE TABLE "org_group_members" (
  "group_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "added_by" bigint NOT NULL,
  "added_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "org_group_members_pkey" PRIMARY KEY (group_id, character_id)
);

CREATE TABLE "org_groups" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "name" text NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "created_by" bigint NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "member_count" integer DEFAULT 0 NOT NULL,
  CONSTRAINT "org_groups_pkey" PRIMARY KEY (id),
  CONSTRAINT "org_groups_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text]))
);

CREATE TABLE "owner_permissions" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "permission" text NOT NULL,
  "kind" text NOT NULL,
  "ref" text DEFAULT ''::text NOT NULL,
  "updated_by" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "owner_permissions_pkey" PRIMARY KEY (owner_kind, owner_id, permission),
  CONSTRAINT "owner_permissions_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text]))
);

CREATE TABLE "pi_plans" (
  "token" text NOT NULL,
  "user_id" bigint DEFAULT 0 NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "request" jsonb NOT NULL,
  "solution" jsonb NOT NULL,
  CONSTRAINT "pi_plans_pkey" PRIMARY KEY (token)
);

CREATE TABLE "pilot_activity_applied" (
  "killmail_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  CONSTRAINT "pilot_activity_applied_pkey" PRIMARY KEY (killmail_id, character_id)
);

CREATE TABLE "pilot_activity_hours" (
  "character_id" bigint NOT NULL,
  "hour" smallint NOT NULL,
  "events" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "pilot_activity_hours_pkey" PRIMARY KEY (character_id, hour)
);

CREATE TABLE "pilot_activity_profiles" (
  "character_id" bigint NOT NULL,
  "backfilled_at" timestamp with time zone,
  "updated_at" timestamp with time zone NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "losses" bigint DEFAULT 0 NOT NULL,
  "final_blows" bigint DEFAULT 0 NOT NULL,
  "gang_total" bigint DEFAULT 0 NOT NULL,
  "gang_samples" bigint DEFAULT 0 NOT NULL,
  "usual_ship_type_id" bigint DEFAULT 0 NOT NULL,
  "last_active_at" timestamp with time zone,
  "mend_cursor_time" timestamp with time zone,
  "mend_cursor_id" bigint DEFAULT 0 NOT NULL,
  "mended_at" timestamp with time zone,
  CONSTRAINT "pilot_activity_profiles_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "pilot_activity_ships" (
  "character_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL,
  "flown" bigint DEFAULT 0 NOT NULL,
  "final_blows" bigint DEFAULT 0 NOT NULL,
  "lost" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "pilot_activity_ships_pkey" PRIMARY KEY (character_id, ship_type_id)
);

CREATE TABLE "pilot_activity_systems" (
  "character_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "events" bigint DEFAULT 0 NOT NULL,
  "last_at" timestamp with time zone NOT NULL,
  CONSTRAINT "pilot_activity_systems_pkey" PRIMARY KEY (character_id, system_id)
);

CREATE TABLE "pilot_name_wants" (
  "normalized_name" text NOT NULL,
  "display_name" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "character_id" bigint DEFAULT 0 NOT NULL,
  "requested_at" timestamp with time zone NOT NULL,
  "resolved_at" timestamp with time zone,
  "next_try_at" timestamp with time zone,
  "attempts" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "pilot_name_wants_pkey" PRIMARY KEY (normalized_name)
);

CREATE TABLE "pilot_records" (
  "character_id" bigint NOT NULL,
  "payload" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "fetched_at" timestamp with time zone,
  "priority" bigint DEFAULT 0 NOT NULL,
  "noted_at" timestamp with time zone,
  CONSTRAINT "pilot_records_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "place_stats_meta" (
  "kind" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "cached_until" timestamp with time zone NOT NULL,
  "source_etag" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "place_stats_meta_pkey" PRIMARY KEY (kind)
);

CREATE TABLE "planet_names" (
  "planet_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "resolved_at" timestamp with time zone,
  CONSTRAINT "planet_names_pkey" PRIMARY KEY (planet_id)
);

CREATE TABLE "profit_daily" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "day" text NOT NULL,
  "activity" text NOT NULL,
  "income" double precision DEFAULT 0 NOT NULL,
  "costs" double precision DEFAULT 0 NOT NULL,
  "lp_delta" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "profit_daily_pkey" PRIMARY KEY (owner_kind, owner_id, day, activity)
);

CREATE TABLE "pub_contract_bids" (
  "bid_id" bigint NOT NULL,
  "contract_id" bigint NOT NULL,
  "amount" double precision DEFAULT 0 NOT NULL,
  "date_bid" timestamp with time zone NOT NULL,
  CONSTRAINT "pub_contract_bids_pkey" PRIMARY KEY (bid_id)
);

CREATE TABLE "pub_contract_corpus_stats" (
  "id" integer NOT NULL,
  "open_contracts" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "pub_contract_corpus_stats_pkey" PRIMARY KEY (id)
);

CREATE TABLE "pub_contract_items" (
  "record_id" bigint NOT NULL,
  "contract_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "item_id" bigint,
  "quantity" bigint DEFAULT 0 NOT NULL,
  "is_included" boolean DEFAULT true NOT NULL,
  "is_blueprint_copy" boolean DEFAULT false NOT NULL,
  "runs" bigint,
  "material_efficiency" bigint,
  "time_efficiency" bigint,
  "unit_price" double precision,
  "line_value" double precision,
  "price_tier" text DEFAULT ''::text NOT NULL,
  "price_asof" timestamp with time zone,
  CONSTRAINT "pub_contract_items_pkey" PRIMARY KEY (record_id)
);

CREATE TABLE "pub_contract_sweep_state" (
  "region_id" bigint NOT NULL,
  "next_page" bigint DEFAULT 0 NOT NULL,
  "total_pages" bigint DEFAULT 0 NOT NULL,
  "cycle" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "pub_contract_sweep_state_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "pub_contracts" (
  "contract_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "type" text NOT NULL,
  "issuer_id" bigint DEFAULT 0 NOT NULL,
  "issuer_corporation_id" bigint DEFAULT 0 NOT NULL,
  "for_corporation" boolean DEFAULT false NOT NULL,
  "title" text DEFAULT ''::text NOT NULL,
  "price" double precision DEFAULT 0 NOT NULL,
  "buyout" double precision DEFAULT 0 NOT NULL,
  "reward" double precision DEFAULT 0 NOT NULL,
  "collateral" double precision DEFAULT 0 NOT NULL,
  "volume" double precision DEFAULT 0 NOT NULL,
  "start_location_id" bigint DEFAULT 0 NOT NULL,
  "end_location_id" bigint DEFAULT 0 NOT NULL,
  "date_issued" timestamp with time zone NOT NULL,
  "date_expired" timestamp with time zone NOT NULL,
  "days_to_complete" bigint DEFAULT 0 NOT NULL,
  "items_state" text DEFAULT 'pending'::text NOT NULL,
  "last_cycle" bigint DEFAULT 0 NOT NULL,
  "first_seen" timestamp with time zone NOT NULL,
  "last_seen" timestamp with time zone NOT NULL,
  "offered_value" double precision DEFAULT 0 NOT NULL,
  "want_value" double precision DEFAULT 0 NOT NULL,
  "deal_ratio" double precision,
  "priced_lines" bigint DEFAULT 0 NOT NULL,
  "total_lines" bigint DEFAULT 0 NOT NULL,
  "tier_mix" text DEFAULT ''::text NOT NULL,
  "priced_at" timestamp with time zone,
  "items_attempts" bigint DEFAULT 0 NOT NULL,
  "items_error" text DEFAULT ''::text NOT NULL,
  "departed_at" timestamp with time zone,
  "depart_kind" text,
  "items_stored_at" timestamp with time zone,
  "offered_cost" double precision,
  "want_cost" double precision,
  "offered_buy" double precision,
  "want_buy" double precision,
  "deal_evidence" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "pub_contracts_pkey" PRIMARY KEY (contract_id)
);

CREATE TABLE "public_fit_pages" (
  "fit_id" bigint NOT NULL,
  "fit_updated_at" timestamp with time zone NOT NULL,
  "sde_stamp" text DEFAULT ''::text NOT NULL,
  "complete" boolean DEFAULT true NOT NULL,
  "built_at" timestamp with time zone DEFAULT now() NOT NULL,
  "body" jsonb NOT NULL,
  CONSTRAINT "public_fit_pages_pkey" PRIMARY KEY (fit_id)
);

CREATE TABLE "public_structures" (
  "structure_id" bigint NOT NULL,
  "refreshed_at" timestamp with time zone NOT NULL,
  CONSTRAINT "public_structures_pkey" PRIMARY KEY (structure_id)
);

CREATE TABLE "pulse_events" (
  "corp_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "key" text NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "pulse_events_pkey" PRIMARY KEY (corp_id, kind, key, at)
);

CREATE TABLE "pulse_seen" (
  "corp_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "key" text NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "pulse_seen_pkey" PRIMARY KEY (corp_id, kind, key)
);

CREATE TABLE "push_subscriptions" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "endpoint" text NOT NULL,
  "p256dh" text NOT NULL,
  "auth" text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_ok_at" timestamp with time zone,
  "failures" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "push_subscriptions_pkey" PRIMARY KEY (id),
  CONSTRAINT "push_subscriptions_endpoint_key" UNIQUE (endpoint)
);

CREATE TABLE "region_activity_stats" (
  "region_id" bigint NOT NULL,
  "ship_kills_1h" bigint DEFAULT 0 NOT NULL,
  "pod_kills_1h" bigint DEFAULT 0 NOT NULL,
  "npc_kills_1h" bigint DEFAULT 0 NOT NULL,
  "jumps_1h" bigint DEFAULT 0 NOT NULL,
  "ship_kills_24h" bigint DEFAULT 0 NOT NULL,
  "pod_kills_24h" bigint DEFAULT 0 NOT NULL,
  "npc_kills_24h" bigint DEFAULT 0 NOT NULL,
  "jumps_24h" bigint DEFAULT 0 NOT NULL,
  "ship_kills_day" double precision DEFAULT 0 NOT NULL,
  "pod_kills_day" double precision DEFAULT 0 NOT NULL,
  "npc_kills_day" double precision DEFAULT 0 NOT NULL,
  "jumps_day" double precision DEFAULT 0 NOT NULL,
  "hours_covered" integer DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "region_activity_stats_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "release_builds" (
  "hash" text NOT NULL,
  "kind" text NOT NULL,
  "label" text NOT NULL,
  "learned_at" timestamp with time zone NOT NULL,
  CONSTRAINT "release_builds_pkey" PRIMARY KEY (hash)
);

CREATE TABLE "restock_targets" (
  "user_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "target_qty" bigint DEFAULT 0 NOT NULL,
  "min_margin_pct" double precision DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "restock_targets_pkey" PRIMARY KEY (user_id, type_id)
);

CREATE TABLE "scans" (
  "id" text NOT NULL,
  "kind" text NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "user_id" bigint DEFAULT 0 NOT NULL,
  "raw" text NOT NULL,
  "result" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "group_id" text DEFAULT ''::text NOT NULL,
  "dscan_rows" text,
  CONSTRAINT "scans_pkey" PRIMARY KEY (id)
);

CREATE TABLE "sde_api_blobs" (
  "table_name" text NOT NULL,
  "version" text NOT NULL,
  "body" bytea NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  CONSTRAINT "sde_api_blobs_pkey" PRIMARY KEY (table_name)
);

CREATE TABLE "sde_attribute_types" (
  "attribute_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "stackable" bigint DEFAULT 1 NOT NULL,
  "high_is_good" bigint DEFAULT 1 NOT NULL,
  "unit_id" bigint DEFAULT 0 NOT NULL,
  "default_value" double precision DEFAULT 0 NOT NULL,
  "display_name" text DEFAULT ''::text NOT NULL,
  "published" bigint DEFAULT 0 NOT NULL,
  "display_when_zero" bigint DEFAULT 0 NOT NULL,
  "category_id" bigint DEFAULT 0 NOT NULL,
  "icon_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_attribute_types_pkey" PRIMARY KEY (attribute_id)
);

CREATE TABLE "sde_blueprint_materials" (
  "blueprint_type_id" bigint NOT NULL,
  "material_type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  CONSTRAINT "sde_blueprint_materials_pkey" PRIMARY KEY (blueprint_type_id, material_type_id)
);

CREATE TABLE "sde_blueprint_skills" (
  "blueprint_type_id" bigint NOT NULL,
  "skill_type_id" bigint NOT NULL,
  "level" bigint NOT NULL,
  CONSTRAINT "sde_blueprint_skills_pkey" PRIMARY KEY (blueprint_type_id, skill_type_id)
);

CREATE TABLE "sde_blueprints" (
  "blueprint_type_id" bigint NOT NULL,
  "product_type_id" bigint NOT NULL,
  "product_quantity" bigint DEFAULT 1 NOT NULL,
  "max_production_limit" bigint DEFAULT 0 NOT NULL,
  "manufacturing_time_seconds" bigint DEFAULT 0 NOT NULL,
  "copying_time_seconds" bigint DEFAULT 0 NOT NULL,
  "research_me_time_seconds" bigint DEFAULT 0 NOT NULL,
  "research_te_time_seconds" bigint DEFAULT 0 NOT NULL,
  "invention_time_seconds" bigint DEFAULT 0 NOT NULL,
  "is_reaction" boolean DEFAULT false NOT NULL,
  CONSTRAINT "sde_blueprints_pkey" PRIMARY KEY (blueprint_type_id)
);

CREATE TABLE "sde_categories" (
  "category_id" bigint NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "sde_categories_pkey" PRIMARY KEY (category_id)
);

CREATE TABLE "sde_celestials" (
  "item_id" bigint NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "type_id" bigint DEFAULT 0 NOT NULL,
  "radius" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_celestials_pkey" PRIMARY KEY (item_id)
);

CREATE TABLE "sde_character_titles" (
  "title_id" text NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "sde_character_titles_pkey" PRIMARY KEY (title_id)
);

CREATE TABLE "sde_constellations" (
  "constellation_id" bigint NOT NULL,
  "name" text NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_constellations_pkey" PRIMARY KEY (constellation_id)
);

CREATE TABLE "sde_dbuff_modifiers" (
  "dbuff_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "attribute_id" bigint NOT NULL,
  "group_id" bigint DEFAULT 0 NOT NULL,
  "skill_id" bigint DEFAULT 0 NOT NULL
);

CREATE TABLE "sde_dbuffs" (
  "dbuff_id" bigint NOT NULL,
  "display_name" text DEFAULT ''::text NOT NULL,
  "aggregate" text DEFAULT ''::text NOT NULL,
  "operation" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_dbuffs_pkey" PRIMARY KEY (dbuff_id)
);

CREATE TABLE "sde_effect_modifiers" (
  "effect_id" bigint NOT NULL,
  "domain" text DEFAULT ''::text NOT NULL,
  "func" text DEFAULT ''::text NOT NULL,
  "modified_attr" bigint DEFAULT 0 NOT NULL,
  "modifying_attr" bigint DEFAULT 0 NOT NULL,
  "operation" bigint DEFAULT 0 NOT NULL,
  "group_id" bigint DEFAULT 0 NOT NULL,
  "skill_type_id" bigint DEFAULT 0 NOT NULL
);

CREATE TABLE "sde_effects" (
  "effect_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "category" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_effects_pkey" PRIMARY KEY (effect_id)
);

CREATE TABLE "sde_factions" (
  "faction_id" bigint NOT NULL,
  "name" text NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "militia_corporation_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_factions_pkey" PRIMARY KEY (faction_id)
);

CREATE TABLE "sde_groups" (
  "group_id" bigint NOT NULL,
  "name" text NOT NULL,
  "category_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_groups_pkey" PRIMARY KEY (group_id)
);

CREATE TABLE "sde_invention" (
  "blueprint_type_id" bigint NOT NULL,
  "product_type_id" bigint NOT NULL,
  "runs" bigint DEFAULT 1 NOT NULL,
  "probability" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_invention_pkey" PRIMARY KEY (blueprint_type_id, product_type_id)
);

CREATE TABLE "sde_invention_materials" (
  "blueprint_type_id" bigint NOT NULL,
  "material_type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  CONSTRAINT "sde_invention_materials_pkey" PRIMARY KEY (blueprint_type_id, material_type_id)
);

CREATE TABLE "sde_market_groups" (
  "market_group_id" bigint NOT NULL,
  "parent_group_id" bigint DEFAULT 0 NOT NULL,
  "name" text NOT NULL,
  "icon_id" bigint DEFAULT 0 NOT NULL,
  "has_types" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_market_groups_pkey" PRIMARY KEY (market_group_id)
);

CREATE TABLE "sde_meta" (
  "key" text NOT NULL,
  "value" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_meta_pkey" PRIMARY KEY (key)
);

CREATE TABLE "sde_meta_groups" (
  "meta_group_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_meta_groups_pkey" PRIMARY KEY (meta_group_id)
);

CREATE TABLE "sde_meta_types" (
  "type_id" bigint NOT NULL,
  "parent_type_id" bigint DEFAULT 0 NOT NULL,
  "meta_group_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_meta_types_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "sde_npc_corporations" (
  "corporation_id" bigint NOT NULL,
  "faction_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_npc_corporations_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "sde_override" (
  "id" smallint DEFAULT 1 NOT NULL,
  "label" text NOT NULL,
  "archive" bytea NOT NULL,
  "sha256" text NOT NULL,
  "size_bytes" bigint NOT NULL,
  "files" text NOT NULL,
  "uploaded_by" bigint DEFAULT 0 NOT NULL,
  "uploaded_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "sde_override_pkey" PRIMARY KEY (id),
  CONSTRAINT "sde_override_id_check" CHECK (id = 1)
);

CREATE TABLE "sde_regions" (
  "region_id" bigint NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "sde_regions_pkey" PRIMARY KEY (region_id)
);

CREATE TABLE "sde_reprocessing" (
  "type_id" bigint NOT NULL,
  "material_type_id" bigint NOT NULL,
  "quantity" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_reprocessing_pkey" PRIMARY KEY (type_id, material_type_id)
);

CREATE TABLE "sde_requirements" (
  "type_id" bigint NOT NULL,
  "skill_type_id" bigint NOT NULL,
  "level" bigint NOT NULL,
  CONSTRAINT "sde_requirements_pkey" PRIMARY KEY (type_id, skill_type_id)
);

CREATE TABLE "sde_schematics" (
  "schematic_id" bigint NOT NULL,
  "name" text NOT NULL,
  "cycle_time" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_schematics_pkey" PRIMARY KEY (schematic_id)
);

CREATE TABLE "sde_skill_meta" (
  "type_id" bigint NOT NULL,
  "rank" double precision DEFAULT 1 NOT NULL,
  "primary_attr" bigint DEFAULT 0 NOT NULL,
  "secondary_attr" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_skill_meta_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "sde_stations" (
  "station_id" bigint NOT NULL,
  "name" text NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_stations_pkey" PRIMARY KEY (station_id)
);

CREATE TABLE "sde_system_jumps" (
  "from_system_id" bigint NOT NULL,
  "to_system_id" bigint NOT NULL,
  CONSTRAINT "sde_system_jumps_pkey" PRIMARY KEY (from_system_id, to_system_id)
);

CREATE TABLE "sde_systems" (
  "system_id" bigint NOT NULL,
  "name" text NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "security" double precision DEFAULT 0 NOT NULL,
  "constellation_id" bigint DEFAULT 0 NOT NULL,
  "x" double precision DEFAULT 0 NOT NULL,
  "y" double precision DEFAULT 0 NOT NULL,
  "z" double precision DEFAULT 0 NOT NULL,
  "faction_id" bigint DEFAULT 0 NOT NULL,
  "security_class" text DEFAULT ''::text NOT NULL,
  "position2d_x" double precision DEFAULT 0 NOT NULL,
  "position2d_y" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_systems_pkey" PRIMARY KEY (system_id)
);

CREATE TABLE "sde_traits" (
  "trait_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "skill_id" bigint NOT NULL,
  "bonus" double precision,
  "bonus_text" text DEFAULT ''::text NOT NULL,
  "unit_id" bigint DEFAULT 0 NOT NULL,
  "importance" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_traits_pkey" PRIMARY KEY (trait_id)
);

CREATE TABLE "sde_type_attributes" (
  "type_id" bigint NOT NULL,
  "attribute_id" bigint NOT NULL,
  "value" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_type_attributes_pkey" PRIMARY KEY (type_id, attribute_id)
);

CREATE TABLE "sde_type_effects" (
  "type_id" bigint NOT NULL,
  "effect_id" bigint NOT NULL,
  "is_default" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_type_effects_pkey" PRIMARY KEY (type_id, effect_id)
);

CREATE TABLE "sde_type_physics" (
  "type_id" bigint NOT NULL,
  "mass" double precision DEFAULT 0 NOT NULL,
  "volume" double precision DEFAULT 0 NOT NULL,
  "capacity" double precision DEFAULT 0 NOT NULL,
  "portion_size" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sde_type_physics_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "sde_types" (
  "type_id" bigint NOT NULL,
  "name" text NOT NULL,
  "group_id" bigint DEFAULT 0 NOT NULL,
  "market_group_id" bigint DEFAULT 0 NOT NULL,
  "published" bigint DEFAULT 1 NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_types_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "sde_units" (
  "unit_id" bigint NOT NULL,
  "display_name" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_units_pkey" PRIMARY KEY (unit_id)
);

CREATE TABLE "sde_variation_columns" (
  "root_type_id" bigint NOT NULL,
  "ord" smallint NOT NULL,
  "attribute_id" bigint NOT NULL,
  CONSTRAINT "sde_variation_columns_pkey" PRIMARY KEY (root_type_id, ord)
);

CREATE TABLE "sde_variations" (
  "type_id" bigint NOT NULL,
  "root_type_id" bigint NOT NULL,
  "meta_group_id" bigint DEFAULT 0 NOT NULL,
  "meta_level" double precision DEFAULT 0 NOT NULL,
  "vals" double precision[] DEFAULT '{}'::double precision[] NOT NULL,
  "tier" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "sde_variations_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "sessions" (
  "token" text NOT NULL,
  "data" bytea NOT NULL,
  "expiry" timestamp with time zone NOT NULL,
  CONSTRAINT "sessions_pkey" PRIMARY KEY (token)
);

CREATE TABLE "site_settings" (
  "key" text NOT NULL,
  "value" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "site_settings_pkey" PRIMARY KEY (key)
);

CREATE TABLE "skill_plan_items" (
  "plan_id" bigint NOT NULL,
  "skill_type_id" bigint NOT NULL,
  "target_level" bigint NOT NULL,
  "position" bigint NOT NULL,
  CONSTRAINT "skill_plan_items_pkey" PRIMARY KEY (plan_id, skill_type_id)
);

CREATE TABLE "skill_plans" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "name" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  CONSTRAINT "skill_plans_pkey" PRIMARY KEY (id)
);

CREATE TABLE "snapshot_fetch_state" (
  "character_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "state" text NOT NULL,
  "detail" text DEFAULT ''::text NOT NULL,
  "attempted_at" timestamp with time zone NOT NULL,
  CONSTRAINT "snapshot_fetch_state_pkey" PRIMARY KEY (character_id, kind)
);

CREATE TABLE "sov_campaigns" (
  "campaign_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "constellation_id" bigint DEFAULT 0 NOT NULL,
  "structure_id" bigint DEFAULT 0 NOT NULL,
  "event_type" text DEFAULT ''::text NOT NULL,
  "defender_id" bigint DEFAULT 0 NOT NULL,
  "defender_score" double precision DEFAULT 0 NOT NULL,
  "attackers_score" double precision DEFAULT 0 NOT NULL,
  "start_time" timestamp with time zone NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "sov_campaigns_pkey" PRIMARY KEY (campaign_id)
);

CREATE SEQUENCE "sov_changes_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "sov_changes" (
  "id" bigint DEFAULT nextval('sov_changes_id_seq'::regclass) NOT NULL,
  "system_id" bigint NOT NULL,
  "changed_at" timestamp with time zone NOT NULL,
  "old_alliance_id" bigint DEFAULT 0 NOT NULL,
  "old_corporation_id" bigint DEFAULT 0 NOT NULL,
  "old_faction_id" bigint DEFAULT 0 NOT NULL,
  "new_alliance_id" bigint DEFAULT 0 NOT NULL,
  "new_corporation_id" bigint DEFAULT 0 NOT NULL,
  "new_faction_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "sov_changes_pkey" PRIMARY KEY (id)
);
ALTER SEQUENCE "sov_changes_id_seq" OWNED BY "sov_changes"."id";

CREATE TABLE "sov_fight_kills" (
  "campaign_id" bigint NOT NULL,
  "killmail_id" bigint NOT NULL,
  "killmail_time" timestamp with time zone NOT NULL,
  "system_id" bigint NOT NULL,
  "side" smallint DEFAULT 0 NOT NULL,
  CONSTRAINT "sov_fight_kills_pkey" PRIMARY KEY (campaign_id, killmail_id)
);

CREATE TABLE "sov_fights" (
  "campaign_id" bigint NOT NULL,
  "system_id" bigint NOT NULL,
  "constellation_id" bigint DEFAULT 0 NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "structure_id" bigint DEFAULT 0 NOT NULL,
  "event_type" text DEFAULT ''::text NOT NULL,
  "defender_id" bigint DEFAULT 0 NOT NULL,
  "start_time" timestamp with time zone NOT NULL,
  "first_seen" timestamp with time zone NOT NULL,
  "last_seen" timestamp with time zone NOT NULL,
  "ended_at" timestamp with time zone,
  "defender_score" double precision DEFAULT 0 NOT NULL,
  "attackers_score" double precision DEFAULT 0 NOT NULL,
  "kills" bigint DEFAULT 0 NOT NULL,
  "isk" double precision DEFAULT 0 NOT NULL,
  "defender_lost" bigint DEFAULT 0 NOT NULL,
  "defender_lost_isk" double precision DEFAULT 0 NOT NULL,
  "defender_killed" bigint DEFAULT 0 NOT NULL,
  "defender_killed_isk" double precision DEFAULT 0 NOT NULL,
  "last_kill_at" timestamp with time zone,
  CONSTRAINT "sov_fights_pkey" PRIMARY KEY (campaign_id)
);

CREATE TABLE "srp_policies" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "name" text NOT NULL,
  "mode" text DEFAULT 'manual'::text NOT NULL,
  "percent" integer DEFAULT 100 NOT NULL,
  "max_payout" double precision DEFAULT 0 NOT NULL,
  "requires_doctrine" boolean DEFAULT false NOT NULL,
  "requires_attendance" boolean DEFAULT false NOT NULL,
  "claim_window_hours" integer DEFAULT 720 NOT NULL,
  "ledger_visibility" text DEFAULT 'handlers'::text NOT NULL,
  "policy_text" text DEFAULT ''::text NOT NULL,
  "is_default" boolean DEFAULT false NOT NULL,
  "updated_by" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "srp_policies_pkey" PRIMARY KEY (id),
  CONSTRAINT "srp_policies_claim_window_hours_check" CHECK (claim_window_hours >= 1 AND claim_window_hours <= 720),
  CONSTRAINT "srp_policies_ledger_visibility_check" CHECK (ledger_visibility = ANY (ARRAY['handlers'::text, 'members'::text])),
  CONSTRAINT "srp_policies_max_payout_check" CHECK (max_payout >= 0::double precision),
  CONSTRAINT "srp_policies_mode_check" CHECK (mode = ANY (ARRAY['manual'::text, 'percent_of_loss'::text, 'fixed_by_hull'::text])),
  CONSTRAINT "srp_policies_name_check" CHECK (char_length(name) >= 1 AND char_length(name) <= 60),
  CONSTRAINT "srp_policies_owner_id_check" CHECK (owner_id > 0),
  CONSTRAINT "srp_policies_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text])),
  CONSTRAINT "srp_policies_percent_check" CHECK (percent >= 1 AND percent <= 100)
);

CREATE TABLE "srp_policy_hulls" (
  "policy_id" bigint NOT NULL,
  "ship_type_id" bigint NOT NULL,
  "payout" double precision NOT NULL,
  CONSTRAINT "srp_policy_hulls_pkey" PRIMARY KEY (policy_id, ship_type_id),
  CONSTRAINT "srp_policy_hulls_payout_check" CHECK (payout >= 0::double precision)
);

CREATE TABLE "srp_requests" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "corporation_id" bigint NOT NULL,
  "op_id" bigint NOT NULL,
  "killmail_id" bigint NOT NULL,
  "killmail_hash" text DEFAULT ''::text NOT NULL,
  "character_id" bigint NOT NULL,
  "user_id" bigint,
  "ship_type_id" bigint DEFAULT 0 NOT NULL,
  "solar_system_id" bigint DEFAULT 0 NOT NULL,
  "lost_at" timestamp with time zone NOT NULL,
  "loss_value" double precision DEFAULT 0 NOT NULL,
  "note" text DEFAULT ''::text NOT NULL,
  "status" text DEFAULT 'open'::text NOT NULL,
  "payout" double precision DEFAULT 0 NOT NULL,
  "handled_by" bigint DEFAULT 0 NOT NULL,
  "handler_note" text DEFAULT ''::text NOT NULL,
  "handled_at" timestamp with time zone,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "owner_kind" text DEFAULT 'corporation'::text NOT NULL,
  "owner_id" bigint DEFAULT 0 NOT NULL,
  "policy_id" bigint,
  "suggested_payout" double precision DEFAULT 0 NOT NULL,
  "fit_evidence" text DEFAULT ''::text NOT NULL,
  "answered_at" timestamp with time zone,
  "previous_payout" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "srp_requests_pkey" PRIMARY KEY (id),
  CONSTRAINT "srp_requests_killmail_id_key" UNIQUE (killmail_id),
  CONSTRAINT "srp_requests_owner_kind_check" CHECK (owner_kind = ANY (ARRAY['corporation'::text, 'alliance'::text, 'community'::text])),
  CONSTRAINT "srp_requests_owner_matches_corporation" CHECK (owner_kind = 'corporation'::text OR corporation_id = 0 AND owner_id > 0)
);

CREATE TABLE "srp_settings" (
  "corporation_id" bigint NOT NULL,
  "policy" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "srp_settings_pkey" PRIMARY KEY (corporation_id)
);

CREATE TABLE "stats_backlogs" (
  "cycle_at" timestamp with time zone NOT NULL,
  "backlog" text NOT NULL,
  "depth" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_backlogs_pkey" PRIMARY KEY (cycle_at, backlog)
);

CREATE TABLE "stats_backlogs_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "backlog" text NOT NULL,
  "depth_avg" double precision DEFAULT 0 NOT NULL,
  "depth_max" bigint DEFAULT 0 NOT NULL,
  "samples" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_backlogs_hourly_pkey" PRIMARY KEY (hour, backlog)
);

CREATE TABLE "stats_cycle_phases" (
  "cycle_at" timestamp with time zone NOT NULL,
  "phase" text NOT NULL,
  "took_ms" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_cycle_phases_pkey" PRIMARY KEY (cycle_at, phase)
);

CREATE TABLE "stats_cycle_phases_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "phase" text NOT NULL,
  "took_sum_ms" bigint DEFAULT 0 NOT NULL,
  "samples" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_cycle_phases_hourly_pkey" PRIMARY KEY (hour, phase)
);

CREATE TABLE "stats_cycles" (
  "at" timestamp with time zone NOT NULL,
  "took_ms" bigint DEFAULT 0 NOT NULL,
  "fetches" bigint DEFAULT 0 NOT NULL,
  "budget" bigint DEFAULT 0 NOT NULL,
  "deferred" bigint DEFAULT 0 NOT NULL,
  "characters" bigint DEFAULT 0 NOT NULL,
  "esi_state" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "stats_cycles_pkey" PRIMARY KEY (at)
);

CREATE TABLE "stats_cycles_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "cycles" bigint DEFAULT 0 NOT NULL,
  "took_sum_ms" bigint DEFAULT 0 NOT NULL,
  "took_max_ms" bigint DEFAULT 0 NOT NULL,
  "fetches_sum" bigint DEFAULT 0 NOT NULL,
  "deferred_sum" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_cycles_hourly_pkey" PRIMARY KEY (hour)
);

CREATE TABLE "stats_durations_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "bucket" smallint NOT NULL,
  "hits" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_durations_hourly_pkey" PRIMARY KEY (hour, route_group, bucket)
);

CREATE TABLE "stats_durations_minute" (
  "minute" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "bucket" smallint NOT NULL,
  "hits" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_durations_minute_pkey" PRIMARY KEY (minute, route_group, bucket)
);

CREATE TABLE "stats_esi_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "family" text NOT NULL,
  "calls" bigint DEFAULT 0 NOT NULL,
  "errors" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_esi_hourly_pkey" PRIMARY KEY (hour, family)
);

CREATE TABLE "stats_esi_minute" (
  "minute" timestamp with time zone NOT NULL,
  "family" text NOT NULL,
  "calls" bigint DEFAULT 0 NOT NULL,
  "errors" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_esi_minute_pkey" PRIMARY KEY (minute, family)
);

CREATE TABLE "stats_esi_route_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "route" text NOT NULL,
  "status" integer NOT NULL,
  "calls" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_esi_route_hourly_pkey" PRIMARY KEY (hour, route, status)
);

CREATE TABLE "stats_esi_route_minute" (
  "minute" timestamp with time zone NOT NULL,
  "route" text NOT NULL,
  "status" integer NOT NULL,
  "calls" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_esi_route_minute_pkey" PRIMARY KEY (minute, route, status)
);

CREATE TABLE "stats_events_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "kind" text NOT NULL,
  "count" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_events_hourly_pkey" PRIMARY KEY (hour, kind)
);

CREATE TABLE "stats_events_minute" (
  "minute" timestamp with time zone NOT NULL,
  "kind" text NOT NULL,
  "count" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_events_minute_pkey" PRIMARY KEY (minute, kind)
);

CREATE TABLE "stats_host_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "samples" bigint DEFAULT 0 NOT NULL,
  "load1_sum" double precision DEFAULT 0 NOT NULL,
  "load5_sum" double precision DEFAULT 0 NOT NULL,
  "load15_sum" double precision DEFAULT 0 NOT NULL,
  "mem_used_sum" bigint DEFAULT 0 NOT NULL,
  "mem_used_max" bigint DEFAULT 0 NOT NULL,
  "mem_total_bytes" bigint DEFAULT 0 NOT NULL,
  "app_rss_sum" bigint DEFAULT 0 NOT NULL,
  "goroutines_max" bigint DEFAULT 0 NOT NULL,
  "disk_used_bytes" bigint DEFAULT 0 NOT NULL,
  "disk_total_bytes" bigint DEFAULT 0 NOT NULL,
  "load1_max" double precision DEFAULT 0 NOT NULL,
  "cpu_pct_sum" double precision DEFAULT 0 NOT NULL,
  "cpu_pct_max" double precision DEFAULT 0 NOT NULL,
  "app_cpu_pct_sum" double precision DEFAULT 0 NOT NULL,
  "mem_cache_sum" bigint DEFAULT 0 NOT NULL,
  "swap_used_sum" bigint DEFAULT 0 NOT NULL,
  "swap_total_bytes" bigint DEFAULT 0 NOT NULL,
  "heap_inuse_sum" bigint DEFAULT 0 NOT NULL,
  "net_rx_bps_sum" double precision DEFAULT 0 NOT NULL,
  "net_tx_bps_sum" double precision DEFAULT 0 NOT NULL,
  "disk_read_bps_sum" double precision DEFAULT 0 NOT NULL,
  "disk_write_bps_sum" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_host_hourly_pkey" PRIMARY KEY (hour)
);

CREATE TABLE "stats_host_minute" (
  "minute" timestamp with time zone NOT NULL,
  "load1" double precision DEFAULT 0 NOT NULL,
  "load5" double precision DEFAULT 0 NOT NULL,
  "load15" double precision DEFAULT 0 NOT NULL,
  "mem_used_bytes" bigint DEFAULT 0 NOT NULL,
  "mem_total_bytes" bigint DEFAULT 0 NOT NULL,
  "app_rss_bytes" bigint DEFAULT 0 NOT NULL,
  "goroutines" bigint DEFAULT 0 NOT NULL,
  "disk_used_bytes" bigint DEFAULT 0 NOT NULL,
  "disk_total_bytes" bigint DEFAULT 0 NOT NULL,
  "cpu_pct" double precision DEFAULT 0 NOT NULL,
  "app_cpu_pct" double precision DEFAULT 0 NOT NULL,
  "mem_cache_bytes" bigint DEFAULT 0 NOT NULL,
  "swap_used_bytes" bigint DEFAULT 0 NOT NULL,
  "swap_total_bytes" bigint DEFAULT 0 NOT NULL,
  "heap_inuse_bytes" bigint DEFAULT 0 NOT NULL,
  "net_rx_bps" double precision DEFAULT 0 NOT NULL,
  "net_tx_bps" double precision DEFAULT 0 NOT NULL,
  "disk_read_bps" double precision DEFAULT 0 NOT NULL,
  "disk_write_bps" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_host_minute_pkey" PRIMARY KEY (minute)
);

CREATE TABLE "stats_inventory" (
  "hour" timestamp with time zone NOT NULL,
  "name" text NOT NULL,
  "rows_est" bigint DEFAULT 0 NOT NULL,
  "size_bytes" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_inventory_pkey" PRIMARY KEY (hour, name)
);

CREATE TABLE "stats_requests_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "status_class" smallint NOT NULL,
  "requests" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_requests_hourly_pkey" PRIMARY KEY (hour, route_group, status_class)
);

CREATE TABLE "stats_requests_minute" (
  "minute" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "status_class" smallint NOT NULL,
  "requests" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_requests_minute_pkey" PRIMARY KEY (minute, route_group, status_class)
);

CREATE TABLE "stats_usage_hourly" (
  "hour" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "audience" text NOT NULL,
  "requests" bigint DEFAULT 0 NOT NULL,
  "errors" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_usage_hourly_pkey" PRIMARY KEY (hour, route_group, audience)
);

CREATE TABLE "stats_usage_minute" (
  "minute" timestamp with time zone NOT NULL,
  "route_group" text NOT NULL,
  "audience" text NOT NULL,
  "requests" bigint DEFAULT 0 NOT NULL,
  "errors" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "stats_usage_minute_pkey" PRIMARY KEY (minute, route_group, audience)
);

CREATE TABLE "structure_context" (
  "structure_id" bigint NOT NULL,
  "owner_corporation_id" bigint DEFAULT 0 NOT NULL,
  "system_id" bigint DEFAULT 0 NOT NULL,
  "type_id" bigint DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "structure_context_pkey" PRIMARY KEY (structure_id)
);

CREATE TABLE "structure_names" (
  "structure_id" bigint NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "state" text DEFAULT 'pending'::text NOT NULL,
  "resolved_at" timestamp with time zone,
  "source" text DEFAULT 'esi'::text NOT NULL,
  CONSTRAINT "structure_names_pkey" PRIMARY KEY (structure_id)
);

CREATE TABLE "structure_probes" (
  "structure_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "asked_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "structure_probes_pkey" PRIMARY KEY (structure_id, character_id)
);

CREATE TABLE "swarm_applied" (
  "kind" text NOT NULL,
  "key" text NOT NULL,
  "source" text NOT NULL,
  "signer" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "applied_at" timestamp with time zone NOT NULL,
  "verified" boolean DEFAULT false NOT NULL,
  "row_stamp" timestamp with time zone,
  "first_date" text DEFAULT ''::text NOT NULL,
  "last_date" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "swarm_applied_pkey" PRIMARY KEY (kind, key)
);

CREATE TABLE "swarm_counters" (
  "name" text NOT NULL,
  "value" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "swarm_counters_pkey" PRIMARY KEY (name)
);

CREATE TABLE "swarm_identity" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "instance_id" text NOT NULL,
  "public_key" text NOT NULL,
  "sealed_seed" text NOT NULL,
  "created_at" timestamp with time zone NOT NULL,
  "next_gossip_at" timestamp with time zone,
  CONSTRAINT "swarm_identity_pkey" PRIMARY KEY (id),
  CONSTRAINT "swarm_identity_instance_id_key" UNIQUE (instance_id)
);

CREATE TABLE "swarm_peers" (
  "instance_id" text NOT NULL,
  "base_url" text NOT NULL,
  "public_key" text NOT NULL,
  "source" text DEFAULT 'gossip'::text NOT NULL,
  "approved" boolean DEFAULT false NOT NULL,
  "excluded" boolean DEFAULT false NOT NULL,
  "exclude_note" text DEFAULT ''::text NOT NULL,
  "good_checks" bigint DEFAULT 0 NOT NULL,
  "bad_checks" bigint DEFAULT 0 NOT NULL,
  "first_seen" timestamp with time zone NOT NULL,
  "last_seen" timestamp with time zone NOT NULL,
  "last_gossip" timestamp with time zone,
  "key_conflict_at" timestamp with time zone,
  "url_sig" text DEFAULT ''::text NOT NULL,
  "url_issued_at" bigint DEFAULT 0 NOT NULL,
  "last_pulled" timestamp with time zone,
  "last_served" timestamp with time zone,
  "build" text DEFAULT ''::text NOT NULL,
  "probation_checks" integer DEFAULT 0 NOT NULL,
  "probation_since" timestamp with time zone,
  CONSTRAINT "swarm_peers_pkey" PRIMARY KEY (instance_id)
);

CREATE TABLE "swarm_staging" (
  "kind" text NOT NULL,
  "key" text NOT NULL,
  "payload" text NOT NULL,
  "signer" text NOT NULL,
  "signature" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  "received_at" timestamp with time zone NOT NULL,
  "source" text DEFAULT ''::text NOT NULL,
  "deferrals" integer DEFAULT 0 NOT NULL,
  CONSTRAINT "swarm_staging_pkey" PRIMARY KEY (kind, key)
);

CREATE TABLE "system_activity_hours" (
  "system_id" bigint NOT NULL,
  "hour" timestamp with time zone NOT NULL,
  "ship_kills" bigint DEFAULT 0 NOT NULL,
  "npc_kills" bigint DEFAULT 0 NOT NULL,
  "pod_kills" bigint DEFAULT 0 NOT NULL,
  "ship_jumps" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "system_activity_hours_pkey" PRIMARY KEY (system_id, hour)
);

CREATE TABLE "system_activity_stats" (
  "system_id" bigint NOT NULL,
  "ship_kills_1h" bigint DEFAULT 0 NOT NULL,
  "pod_kills_1h" bigint DEFAULT 0 NOT NULL,
  "npc_kills_1h" bigint DEFAULT 0 NOT NULL,
  "jumps_1h" bigint DEFAULT 0 NOT NULL,
  "ship_kills_24h" bigint DEFAULT 0 NOT NULL,
  "pod_kills_24h" bigint DEFAULT 0 NOT NULL,
  "npc_kills_24h" bigint DEFAULT 0 NOT NULL,
  "jumps_24h" bigint DEFAULT 0 NOT NULL,
  "ship_kills_day" double precision DEFAULT 0 NOT NULL,
  "pod_kills_day" double precision DEFAULT 0 NOT NULL,
  "npc_kills_day" double precision DEFAULT 0 NOT NULL,
  "jumps_day" double precision DEFAULT 0 NOT NULL,
  "hours_covered" integer DEFAULT 0 NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "system_activity_stats_pkey" PRIMARY KEY (system_id)
);

CREATE TABLE "system_camps" (
  "system_id" bigint NOT NULL,
  "group_kind" text NOT NULL,
  "group_id" bigint NOT NULL,
  "group_name" text DEFAULT ''::text NOT NULL,
  "kills" integer NOT NULL,
  "since" timestamp with time zone NOT NULL,
  "celestial" text DEFAULT ''::text NOT NULL,
  "spread" boolean DEFAULT false NOT NULL,
  "crew" text[] DEFAULT '{}'::text[] NOT NULL,
  "detected_at" timestamp with time zone NOT NULL,
  CONSTRAINT "system_camps_pkey" PRIMARY KEY (system_id)
);

CREATE TABLE "system_sovereignty" (
  "system_id" bigint NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "faction_id" bigint DEFAULT 0 NOT NULL,
  "faction_name" text DEFAULT ''::text NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  "claimed_since" timestamp with time zone,
  "hub_id" bigint DEFAULT 0 NOT NULL,
  "vuln_start" timestamp with time zone,
  "vuln_end" timestamp with time zone,
  "is_capital" boolean DEFAULT false NOT NULL,
  "adm" double precision DEFAULT 0 NOT NULL,
  "military_level" integer DEFAULT 0 NOT NULL,
  "industrial_level" integer DEFAULT 0 NOT NULL,
  "strategic_level" integer DEFAULT 0 NOT NULL,
  CONSTRAINT "system_sovereignty_pkey" PRIMARY KEY (system_id)
);

CREATE TABLE "trade_fold_checkpoints" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "checkpoint_at" timestamp with time zone NOT NULL,
  CONSTRAINT "trade_fold_checkpoints_pkey" PRIMARY KEY (owner_kind, owner_id, type_id)
);

CREATE TABLE "trade_ideas" (
  "id" bigint NOT NULL,
  "body" text DEFAULT ''::text NOT NULL,
  "as_of" timestamp with time zone NOT NULL,
  "model" text DEFAULT ''::text NOT NULL,
  "rows" text,
  CONSTRAINT "trade_ideas_pkey" PRIMARY KEY (id),
  CONSTRAINT "trade_ideas_id_check" CHECK (id = ANY (ARRAY[1::bigint, 2::bigint]))
);

CREATE TABLE "trade_ideas_attempts" (
  "id" bigint NOT NULL,
  "attempted_at" timestamp with time zone NOT NULL,
  "failures" integer DEFAULT 0 NOT NULL,
  CONSTRAINT "trade_ideas_attempts_pkey" PRIMARY KEY (id),
  CONSTRAINT "trade_ideas_attempts_id_check" CHECK (id = 1)
);

CREATE TABLE "trade_item_daily" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "day" text NOT NULL,
  "type_id" bigint NOT NULL,
  "units" bigint DEFAULT 0 NOT NULL,
  "revenue" double precision DEFAULT 0 NOT NULL,
  "cov_units" bigint DEFAULT 0 NOT NULL,
  "cov_revenue" double precision DEFAULT 0 NOT NULL,
  "cov_cost" double precision DEFAULT 0 NOT NULL,
  "cov_tax" double precision DEFAULT 0 NOT NULL,
  "broker" double precision DEFAULT 0 NOT NULL,
  "gap_before_history" bigint DEFAULT 0 NOT NULL,
  "gap_ledger_hole" bigint DEFAULT 0 NOT NULL,
  "gap_no_buy" bigint DEFAULT 0 NOT NULL,
  "gap_no_tax" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "trade_item_daily_pkey" PRIMARY KEY (owner_kind, owner_id, day, type_id)
);

CREATE TABLE "trade_item_window" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "win" integer NOT NULL,
  "type_id" bigint NOT NULL,
  "as_of_day" text NOT NULL,
  "units" bigint DEFAULT 0 NOT NULL,
  "revenue" double precision DEFAULT 0 NOT NULL,
  "cov_units" bigint DEFAULT 0 NOT NULL,
  "cov_revenue" double precision DEFAULT 0 NOT NULL,
  "cov_cost" double precision DEFAULT 0 NOT NULL,
  "cov_tax" double precision DEFAULT 0 NOT NULL,
  "broker" double precision DEFAULT 0 NOT NULL,
  "gap_before_history" bigint DEFAULT 0 NOT NULL,
  "gap_ledger_hole" bigint DEFAULT 0 NOT NULL,
  "gap_no_buy" bigint DEFAULT 0 NOT NULL,
  "gap_no_tax" bigint DEFAULT 0 NOT NULL,
  "prev_cov_net" double precision DEFAULT 0 NOT NULL,
  "prev_broker" double precision DEFAULT 0 NOT NULL,
  "prev_units" bigint DEFAULT 0 NOT NULL,
  "prev_cov_units" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "trade_item_window_pkey" PRIMARY KEY (owner_kind, owner_id, win, type_id)
);

CREATE TABLE "trade_open_lots" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "seq" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "unit_price" double precision NOT NULL,
  "ref_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "trade_open_lots_pkey" PRIMARY KEY (owner_kind, owner_id, type_id, seq)
);

CREATE TABLE "trade_positions" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "cost" double precision NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "trade_positions_pkey" PRIMARY KEY (owner_kind, owner_id, type_id)
);

CREATE TABLE "trade_realized" (
  "owner_kind" text NOT NULL,
  "owner_id" bigint NOT NULL,
  "transaction_id" bigint NOT NULL,
  "day" text NOT NULL,
  "type_id" bigint NOT NULL,
  "quantity" bigint NOT NULL,
  "revenue" double precision NOT NULL,
  "cost" double precision NOT NULL,
  "unmatched_qty" bigint DEFAULT 0 NOT NULL,
  "unmatched_revenue" double precision DEFAULT 0 NOT NULL,
  "planetary" boolean DEFAULT false NOT NULL,
  "pool_kind" text DEFAULT ''::text NOT NULL,
  "pool_id" bigint DEFAULT 0 NOT NULL,
  "gap_kind" text DEFAULT ''::text NOT NULL,
  CONSTRAINT "trade_realized_pkey" PRIMARY KEY (owner_kind, owner_id, transaction_id)
);

CREATE TABLE "trained_banner_dismissals" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "entry_key" text NOT NULL,
  "dismissed_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "trained_banner_dismissals_pkey" PRIMARY KEY (user_id, character_id, entry_key)
);

CREATE TABLE "true_value_contract_observations" (
  "contract_id" bigint NOT NULL,
  "region_id" bigint NOT NULL,
  "type_id" bigint NOT NULL,
  "shape" text DEFAULT 'single'::text NOT NULL,
  "listed_price" double precision DEFAULT 0 NOT NULL,
  "sample_price" double precision DEFAULT 0 NOT NULL,
  "first_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  "expires_at" timestamp with time zone NOT NULL,
  "vanished_at" timestamp with time zone,
  "sold" boolean DEFAULT false NOT NULL,
  "exit_status" bigint,
  "exit_probed_at" timestamp with time zone,
  "is_copy" boolean DEFAULT false NOT NULL,
  "runs" integer DEFAULT 0 NOT NULL,
  "me" smallint DEFAULT 0 NOT NULL,
  "te" smallint DEFAULT 0 NOT NULL,
  "issuer_id" bigint DEFAULT 0 NOT NULL,
  CONSTRAINT "true_value_contract_observations_pkey" PRIMARY KEY (contract_id)
);

CREATE TABLE "true_values" (
  "type_id" bigint NOT NULL,
  "build_cost" double precision DEFAULT 0 NOT NULL,
  "est_sell" double precision,
  "sell_samples" bigint DEFAULT 0 NOT NULL,
  "computed_at" timestamp with time zone DEFAULT now() NOT NULL,
  "profile_version" bigint DEFAULT 0 NOT NULL,
  "sell_source" text DEFAULT ''::text NOT NULL,
  "ask_low" double precision,
  "ask_high" double precision,
  "ask_count" bigint DEFAULT 0 NOT NULL,
  "est_evidence_at" timestamp with time zone,
  CONSTRAINT "true_values_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "true_values_daily" (
  "type_id" bigint NOT NULL,
  "day" date NOT NULL,
  "est_sell" double precision NOT NULL,
  "sell_source" text DEFAULT ''::text NOT NULL,
  "sell_samples" bigint DEFAULT 0 NOT NULL,
  "seeded" boolean DEFAULT false NOT NULL,
  CONSTRAINT "true_values_daily_pkey" PRIMARY KEY (type_id, day)
);

CREATE TABLE "type_details" (
  "type_id" bigint NOT NULL,
  "description" text DEFAULT ''::text NOT NULL,
  "fetched_at" timestamp with time zone,
  "priority" bigint DEFAULT 3 NOT NULL,
  "noted_at" timestamp with time zone,
  CONSTRAINT "type_details_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "type_names" (
  "type_id" bigint NOT NULL,
  "name" text NOT NULL,
  CONSTRAINT "type_names_pkey" PRIMARY KEY (type_id)
);

CREATE TABLE "typing_guesses" (
  "box" text NOT NULL,
  "kind" text NOT NULL,
  "entity_id" bigint NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "noted_at" timestamp with time zone NOT NULL,
  "hit_at" timestamp with time zone,
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "superseded_at" timestamp with time zone,
  CONSTRAINT "typing_guesses_pkey" PRIMARY KEY (id)
);

CREATE TABLE "user_appraisal_prefs" (
  "user_id" bigint NOT NULL,
  "hub_region" bigint DEFAULT 10000002 NOT NULL,
  "mode" text DEFAULT 'sell'::text NOT NULL,
  "percent" double precision DEFAULT 100 NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "refine_rate" double precision DEFAULT 100 NOT NULL,
  "prune_ores" boolean DEFAULT true NOT NULL,
  CONSTRAINT "user_appraisal_prefs_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "user_appraisals" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "user_id" bigint NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "input_text" text DEFAULT ''::text NOT NULL,
  "input_hash" text DEFAULT ''::text NOT NULL,
  "share_token" text DEFAULT ''::text NOT NULL,
  "snapshot" jsonb DEFAULT '{}'::jsonb NOT NULL,
  "total_value" double precision DEFAULT 0 NOT NULL,
  "priced_lines" bigint DEFAULT 0 NOT NULL,
  "total_lines" bigint DEFAULT 0 NOT NULL,
  "is_anonymous" boolean DEFAULT false NOT NULL,
  "last_viewed_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "user_appraisals_pkey" PRIMARY KEY (id)
);

CREATE SEQUENCE "user_industry_facilities_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "user_industry_facilities" (
  "id" bigint DEFAULT nextval('user_industry_facilities_id_seq'::regclass) NOT NULL,
  "user_id" bigint NOT NULL,
  "name" text NOT NULL,
  "structure_id" bigint,
  "system_id" bigint NOT NULL,
  "hull_type_id" bigint NOT NULL,
  "activity" text NOT NULL,
  "me_rig" text DEFAULT 'none'::text NOT NULL,
  "te_rig" text DEFAULT 'none'::text NOT NULL,
  "facility_tax_pct" double precision DEFAULT 0 NOT NULL,
  "sci_override_pct" double precision,
  "is_default" boolean DEFAULT false NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "user_industry_facilities_pkey" PRIMARY KEY (id),
  CONSTRAINT "user_industry_facilities_activity_check" CHECK (activity = ANY (ARRAY['reaction'::text, 'manufacturing'::text])),
  CONSTRAINT "user_industry_facilities_me_rig_check" CHECK (me_rig = ANY (ARRAY['none'::text, 't1'::text, 't2'::text])),
  CONSTRAINT "user_industry_facilities_te_rig_check" CHECK (te_rig = ANY (ARRAY['none'::text, 't1'::text, 't2'::text]))
);
ALTER SEQUENCE "user_industry_facilities_id_seq" OWNED BY "user_industry_facilities"."id";

CREATE TABLE "user_profit_prefs" (
  "user_id" bigint NOT NULL,
  "pooled" boolean DEFAULT true NOT NULL,
  "broker_in_margin" boolean DEFAULT true NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  "industry_region" bigint DEFAULT 10000002 NOT NULL,
  "industry_side" text DEFAULT 'sell'::text NOT NULL,
  "lp_isk_value" double precision DEFAULT 0 NOT NULL,
  CONSTRAINT "user_profit_prefs_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "user_reaction_prefs" (
  "user_id" bigint NOT NULL,
  "facility" text DEFAULT ''::text NOT NULL,
  "region_id" bigint DEFAULT 0 NOT NULL,
  "in_basis" text DEFAULT ''::text NOT NULL,
  "out_basis" text DEFAULT ''::text NOT NULL,
  "haul_isk_m3" double precision DEFAULT 0 NOT NULL,
  "rx_level" integer DEFAULT '-1'::integer NOT NULL,
  "max_job" text DEFAULT ''::text NOT NULL,
  "stages" text DEFAULT ''::text NOT NULL,
  "min_split" text DEFAULT ''::text NOT NULL,
  "sub_running" boolean DEFAULT true NOT NULL,
  "sub_hangar" boolean DEFAULT true NOT NULL,
  "updated_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "user_reaction_prefs_pkey" PRIMARY KEY (user_id)
);

CREATE TABLE "users" (
  "id" bigint GENERATED BY DEFAULT AS IDENTITY,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "home_layout" text DEFAULT ''::text NOT NULL,
  "last_briefing_at" timestamp with time zone,
  "last_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  "is_demo" bigint DEFAULT 0 NOT NULL,
  "viz_prefs" text DEFAULT ''::text NOT NULL,
  "delete_after" timestamp with time zone,
  "customize_prompt_seen_at" timestamp with time zone,
  CONSTRAINT "users_pkey" PRIMARY KEY (id)
);

CREATE TABLE "verified_pilots" (
  "character_id" bigint NOT NULL,
  "name" text NOT NULL,
  "owner_hash" text DEFAULT ''::text NOT NULL,
  "corporation_id" bigint DEFAULT 0 NOT NULL,
  "alliance_id" bigint DEFAULT 0 NOT NULL,
  "affiliation_at" timestamp with time zone,
  "verified_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_seen_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "verified_pilots_pkey" PRIMARY KEY (character_id)
);

CREATE TABLE "wallet_history" (
  "user_id" bigint NOT NULL,
  "character_id" bigint NOT NULL,
  "day" text NOT NULL,
  "balance" double precision NOT NULL,
  "net_worth" double precision,
  "sampled_at" timestamp with time zone NOT NULL,
  CONSTRAINT "wallet_history_pkey" PRIMARY KEY (user_id, character_id, day)
);

CREATE TABLE "war_details" (
  "war_id" bigint NOT NULL,
  "payload" text NOT NULL,
  "fetched_at" timestamp with time zone NOT NULL,
  CONSTRAINT "war_details_pkey" PRIMARY KEY (war_id)
);

CREATE SEQUENCE "webauthn_credentials_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "webauthn_credentials" (
  "id" bigint DEFAULT nextval('webauthn_credentials_id_seq'::regclass) NOT NULL,
  "user_id" bigint NOT NULL,
  "credential_id" bytea NOT NULL,
  "public_key" bytea NOT NULL,
  "sign_count" bigint DEFAULT 0 NOT NULL,
  "transports" text DEFAULT ''::text NOT NULL,
  "attestation_format" text DEFAULT ''::text NOT NULL,
  "name" text DEFAULT ''::text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  "last_used_at" timestamp with time zone,
  CONSTRAINT "webauthn_credentials_pkey" PRIMARY KEY (id),
  CONSTRAINT "webauthn_credentials_credential_id_key" UNIQUE (credential_id)
);
ALTER SEQUENCE "webauthn_credentials_id_seq" OWNED BY "webauthn_credentials"."id";

CREATE SEQUENCE "webauthn_events_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "webauthn_events" (
  "id" bigint DEFAULT nextval('webauthn_events_id_seq'::regclass) NOT NULL,
  "user_id" bigint NOT NULL,
  "kind" text NOT NULL,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "webauthn_events_pkey" PRIMARY KEY (id)
);
ALTER SEQUENCE "webauthn_events_id_seq" OWNED BY "webauthn_events"."id";

CREATE SEQUENCE "webauthn_recovery_codes_id_seq" AS int8 START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1 NO CYCLE;
CREATE TABLE "webauthn_recovery_codes" (
  "id" bigint DEFAULT nextval('webauthn_recovery_codes_id_seq'::regclass) NOT NULL,
  "user_id" bigint NOT NULL,
  "code_hash" text NOT NULL,
  "used_at" timestamp with time zone,
  "created_at" timestamp with time zone DEFAULT now() NOT NULL,
  CONSTRAINT "webauthn_recovery_codes_pkey" PRIMARY KEY (id)
);
ALTER SEQUENCE "webauthn_recovery_codes_id_seq" OWNED BY "webauthn_recovery_codes"."id";

CREATE TABLE "widget_configs" (
  "user_id" bigint NOT NULL,
  "widget_id" text NOT NULL,
  "config" text DEFAULT '{}'::text NOT NULL,
  "updated_at" timestamp with time zone NOT NULL,
  CONSTRAINT "widget_configs_pkey" PRIMARY KEY (user_id, widget_id)
);

ALTER TABLE "abyssal_wants" ADD CONSTRAINT "abyssal_wants_key_id_fkey" FOREIGN KEY (key_id) REFERENCES api_keys(id) ON DELETE CASCADE;
ALTER TABLE "account_link_choices" ADD CONSTRAINT "account_link_choices_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "api_key_usage" ADD CONSTRAINT "api_key_usage_key_id_fkey" FOREIGN KEY (key_id) REFERENCES api_keys(id) ON DELETE CASCADE;
ALTER TABLE "api_keys" ADD CONSTRAINT "api_keys_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "appraisal_anonymous_owner" ADD CONSTRAINT "appraisal_anonymous_owner_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_findings" ADD CONSTRAINT "battle_fight_findings_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_kills" ADD CONSTRAINT "battle_fight_kills_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_moments" ADD CONSTRAINT "battle_fight_moments_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_parties" ADD CONSTRAINT "battle_fight_parties_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_series" ADD CONSTRAINT "battle_fight_series_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_tackles" ADD CONSTRAINT "battle_fight_tackles_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fight_weapons" ADD CONSTRAINT "battle_fight_weapons_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "battle_fights" ADD CONSTRAINT "battle_fights_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "blueprint_buildable" ADD CONSTRAINT "blueprint_buildable_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "blueprint_buildable" ADD CONSTRAINT "blueprint_buildable_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "blueprint_buildable_folds" ADD CONSTRAINT "blueprint_buildable_folds_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "blueprint_pins" ADD CONSTRAINT "blueprint_pins_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "briefing_dismissals" ADD CONSTRAINT "briefing_dismissals_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "character_corporations" ADD CONSTRAINT "character_corporations_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "character_snapshots" ADD CONSTRAINT "character_snapshots_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "characters" ADD CONSTRAINT "characters_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "clone_names" ADD CONSTRAINT "clone_names_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "community_members" ADD CONSTRAINT "community_members_community_id_fkey" FOREIGN KEY (community_id) REFERENCES communities(id) ON DELETE CASCADE;
ALTER TABLE "contract_details" ADD CONSTRAINT "contract_details_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "discord_channel_access" ADD CONSTRAINT "discord_channel_access_guild_id_fkey" FOREIGN KEY (guild_id) REFERENCES discord_guilds(guild_id) ON DELETE CASCADE;
ALTER TABLE "discord_links" ADD CONSTRAINT "discord_links_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "discord_role_rules" ADD CONSTRAINT "discord_role_rules_guild_id_fkey" FOREIGN KEY (guild_id) REFERENCES discord_guilds(guild_id) ON DELETE CASCADE;
ALTER TABLE "doctrine_fit_readiness" ADD CONSTRAINT "doctrine_fit_readiness_fit_id_fkey" FOREIGN KEY (fit_id) REFERENCES doctrine_fits(id) ON DELETE CASCADE;
ALTER TABLE "doctrine_fit_readiness" ADD CONSTRAINT "doctrine_fit_readiness_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "doctrine_fits" ADD CONSTRAINT "doctrine_fits_doctrine_id_fkey" FOREIGN KEY (doctrine_id) REFERENCES doctrines(id) ON DELETE CASCADE;
ALTER TABLE "doctrine_readiness" ADD CONSTRAINT "doctrine_readiness_doctrine_id_fkey" FOREIGN KEY (doctrine_id) REFERENCES doctrines(id) ON DELETE CASCADE;
ALTER TABLE "doctrine_readiness" ADD CONSTRAINT "doctrine_readiness_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "doctrine_readiness_folds" ADD CONSTRAINT "doctrine_readiness_folds_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "fit_ratings" ADD CONSTRAINT "fit_ratings_fit_id_fkey" FOREIGN KEY (fit_id) REFERENCES local_fittings(id) ON DELETE CASCADE;
ALTER TABLE "fit_ratings" ADD CONSTRAINT "fit_ratings_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "fitting_anonymous_owner" ADD CONSTRAINT "fitting_anonymous_owner_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_detail" ADD CONSTRAINT "fleet_battle_detail_fleet_battle_id_fkey" FOREIGN KEY (fleet_battle_id) REFERENCES fleet_battles(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_fights" ADD CONSTRAINT "fleet_battle_fights_fight_id_fkey" FOREIGN KEY (fight_id) REFERENCES battle_fights(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_fights" ADD CONSTRAINT "fleet_battle_fights_fleet_battle_id_fkey" FOREIGN KEY (fleet_battle_id) REFERENCES fleet_battles(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_kills" ADD CONSTRAINT "fleet_battle_kills_fleet_battle_id_fkey" FOREIGN KEY (fleet_battle_id) REFERENCES fleet_battles(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_pilots" ADD CONSTRAINT "fleet_battle_pilots_fleet_battle_id_fkey" FOREIGN KEY (fleet_battle_id) REFERENCES fleet_battles(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battle_series" ADD CONSTRAINT "fleet_battle_series_fleet_battle_id_fkey" FOREIGN KEY (fleet_battle_id) REFERENCES fleet_battles(id) ON DELETE CASCADE;
ALTER TABLE "fleet_battles" ADD CONSTRAINT "fleet_battles_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "fleet_report_state" ADD CONSTRAINT "fleet_report_state_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "fleet_score_mails" ADD CONSTRAINT "fleet_score_mails_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "fleet_score_pilots" ADD CONSTRAINT "fleet_score_pilots_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "foresight_targets" ADD CONSTRAINT "foresight_targets_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "global_notice_dismissals" ADD CONSTRAINT "global_notice_dismissals_notice_id_fkey" FOREIGN KEY (notice_id) REFERENCES global_notices(id) ON DELETE CASCADE;
ALTER TABLE "global_notice_dismissals" ADD CONSTRAINT "global_notice_dismissals_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "industry_facility_bonuses" ADD CONSTRAINT "industry_facility_bonuses_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "intel_channel_grants" ADD CONSTRAINT "intel_channel_grants_channel_id_fkey" FOREIGN KEY (channel_id) REFERENCES intel_channels(id) ON DELETE CASCADE;
ALTER TABLE "intel_channel_rules" ADD CONSTRAINT "intel_channel_rules_channel_id_fkey" FOREIGN KEY (channel_id) REFERENCES intel_channels(id) ON DELETE CASCADE;
ALTER TABLE "intel_reports" ADD CONSTRAINT "intel_reports_channel_id_fkey" FOREIGN KEY (channel_id) REFERENCES intel_channels(id) ON DELETE CASCADE;
ALTER TABLE "intel_watch" ADD CONSTRAINT "intel_watch_channel_id_fkey" FOREIGN KEY (channel_id) REFERENCES intel_channels(id) ON DELETE CASCADE;
ALTER TABLE "killmail_details" ADD CONSTRAINT "killmail_details_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "local_fittings" ADD CONSTRAINT "local_fittings_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "market_basket_item_stats" ADD CONSTRAINT "market_basket_item_stats_basket_id_fkey" FOREIGN KEY (basket_id) REFERENCES market_baskets(id) ON DELETE CASCADE;
ALTER TABLE "market_basket_items" ADD CONSTRAINT "market_basket_items_basket_id_fkey" FOREIGN KEY (basket_id) REFERENCES market_baskets(id) ON DELETE CASCADE;
ALTER TABLE "market_basket_summary" ADD CONSTRAINT "market_basket_summary_basket_id_fkey" FOREIGN KEY (basket_id) REFERENCES market_baskets(id) ON DELETE CASCADE;
ALTER TABLE "market_basket_values_daily" ADD CONSTRAINT "market_basket_values_daily_basket_id_fkey" FOREIGN KEY (basket_id) REFERENCES market_baskets(id) ON DELETE CASCADE;
ALTER TABLE "market_baskets" ADD CONSTRAINT "market_baskets_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "market_watchlist" ADD CONSTRAINT "market_watchlist_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "market_watchlist_baskets" ADD CONSTRAINT "market_watchlist_baskets_basket_id_fkey" FOREIGN KEY (basket_id) REFERENCES market_baskets(id) ON DELETE CASCADE;
ALTER TABLE "market_watchlist_baskets" ADD CONSTRAINT "market_watchlist_baskets_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "notification_seen" ADD CONSTRAINT "notification_seen_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "notifications" ADD CONSTRAINT "notifications_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "op_access_rules" ADD CONSTRAINT "op_access_rules_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_attendance" ADD CONSTRAINT "op_attendance_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_battle_consent" ADD CONSTRAINT "op_battle_consent_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_battle_consent" ADD CONSTRAINT "op_battle_consent_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "op_commanders" ADD CONSTRAINT "op_commanders_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_composition" ADD CONSTRAINT "op_composition_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_invites" ADD CONSTRAINT "op_invites_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_member_tags" ADD CONSTRAINT "op_member_tags_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_signups" ADD CONSTRAINT "op_signups_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "op_signups" ADD CONSTRAINT "op_signups_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "ops" ADD CONSTRAINT "ops_srp_policy_id_fkey" FOREIGN KEY (srp_policy_id) REFERENCES srp_policies(id) ON DELETE SET NULL;
ALTER TABLE "order_health" ADD CONSTRAINT "order_health_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "order_lifecycle" ADD CONSTRAINT "order_lifecycle_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "org_group_members" ADD CONSTRAINT "org_group_members_group_id_fkey" FOREIGN KEY (group_id) REFERENCES org_groups(id) ON DELETE CASCADE;
ALTER TABLE "public_fit_pages" ADD CONSTRAINT "public_fit_pages_fit_id_fkey" FOREIGN KEY (fit_id) REFERENCES local_fittings(id) ON DELETE CASCADE;
ALTER TABLE "push_subscriptions" ADD CONSTRAINT "push_subscriptions_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "restock_targets" ADD CONSTRAINT "restock_targets_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "skill_plan_items" ADD CONSTRAINT "skill_plan_items_plan_id_fkey" FOREIGN KEY (plan_id) REFERENCES skill_plans(id) ON DELETE CASCADE;
ALTER TABLE "skill_plans" ADD CONSTRAINT "skill_plans_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "skill_plans" ADD CONSTRAINT "skill_plans_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "snapshot_fetch_state" ADD CONSTRAINT "snapshot_fetch_state_character_id_fkey" FOREIGN KEY (character_id) REFERENCES characters(character_id) ON DELETE CASCADE;
ALTER TABLE "srp_policy_hulls" ADD CONSTRAINT "srp_policy_hulls_policy_id_fkey" FOREIGN KEY (policy_id) REFERENCES srp_policies(id) ON DELETE CASCADE;
ALTER TABLE "srp_requests" ADD CONSTRAINT "srp_requests_op_id_fkey" FOREIGN KEY (op_id) REFERENCES ops(id) ON DELETE CASCADE;
ALTER TABLE "srp_requests" ADD CONSTRAINT "srp_requests_policy_id_fkey" FOREIGN KEY (policy_id) REFERENCES srp_policies(id) ON DELETE SET NULL;
ALTER TABLE "srp_requests" ADD CONSTRAINT "srp_requests_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE "trained_banner_dismissals" ADD CONSTRAINT "trained_banner_dismissals_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "user_appraisal_prefs" ADD CONSTRAINT "user_appraisal_prefs_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "user_appraisals" ADD CONSTRAINT "user_appraisals_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "user_industry_facilities" ADD CONSTRAINT "user_industry_facilities_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "user_profit_prefs" ADD CONSTRAINT "user_profit_prefs_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "user_reaction_prefs" ADD CONSTRAINT "user_reaction_prefs_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "wallet_history" ADD CONSTRAINT "wallet_history_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "webauthn_credentials" ADD CONSTRAINT "webauthn_credentials_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "webauthn_events" ADD CONSTRAINT "webauthn_events_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "webauthn_recovery_codes" ADD CONSTRAINT "webauthn_recovery_codes_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE "widget_configs" ADD CONSTRAINT "widget_configs_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

CREATE INDEX abyssal_item_values_daily_day_idx ON public.abyssal_item_values_daily USING btree (day);
CREATE INDEX abyssal_items_family_score_idx ON public.abyssal_items USING btree (family, score);
CREATE INDEX abyssal_items_mutator_idx ON public.abyssal_items USING btree (mutator_type_id);
CREATE INDEX abyssal_items_scored_idx ON public.abyssal_items USING btree (scored_at);
CREATE INDEX abyssal_items_type_idx ON public.abyssal_items USING btree (type_id);
CREATE INDEX abyssal_mappings_applicable_idx ON public.abyssal_mappings USING btree (applicable_type_id);
CREATE INDEX abyssal_mappings_resulting_idx ON public.abyssal_mappings USING btree (resulting_type_id);
CREATE INDEX abyssal_sightings_contract_idx ON public.abyssal_sightings USING btree (contract_id);
CREATE INDEX abyssal_sightings_live_item_idx ON public.abyssal_sightings USING btree (item_id) WHERE (departed_at IS NULL);
CREATE INDEX abyssal_sightings_sale_probe_idx ON public.abyssal_sightings USING btree (departed_at) WHERE ((depart_kind = 'vanished'::text) AND (sale_probed_at IS NULL));
CREATE INDEX abyssal_wants_pending_idx ON public.abyssal_wants USING btree (requested_at) WHERE (state = 'pending'::text);
CREATE INDEX abyssal_wants_user_pending_idx ON public.abyssal_wants USING btree (user_id) WHERE (state = 'pending'::text);
CREATE INDEX admin_audit_action_idx ON public.admin_audit USING btree (action, at DESC);
CREATE INDEX admin_audit_at_idx ON public.admin_audit USING btree (at DESC, id DESC);
CREATE INDEX admin_audit_user_idx ON public.admin_audit USING btree (user_id, at DESC);
CREATE INDEX alliance_bridges_alliance ON public.alliance_bridges USING btree (alliance_id) WHERE (alliance_id <> 0);
CREATE INDEX alliance_bridges_corporation ON public.alliance_bridges USING btree (corporation_id);
CREATE INDEX alliance_records_drain_idx ON public.alliance_records USING btree (state, priority DESC, noted_at DESC NULLS LAST);
CREATE INDEX api_keys_user_idx ON public.api_keys USING btree (user_id);
CREATE INDEX asset_item_values_place_idx ON public.asset_item_values USING btree (user_id, location_id, division);
CREATE INDEX asset_item_values_user_abyssal_idx ON public.asset_item_values USING btree (user_id, character_id) WHERE is_abyssal;
CREATE INDEX asset_item_values_user_div_idx ON public.asset_item_values USING btree (user_id, division);
CREATE INDEX asset_item_values_user_item_idx ON public.asset_item_values USING btree (user_id, item_id);
CREATE INDEX asset_location_values_user_idx ON public.asset_location_values USING btree (user_id, location_id);
CREATE INDEX battle_fight_kills_mail_idx ON public.battle_fight_kills USING btree (killmail_id);
CREATE INDEX battle_fights_char_idx ON public.battle_fights USING btree (character_id, started_at DESC);
CREATE INDEX battle_fights_merge_dirty ON public.battle_fights USING btree (merge_dirty_seq) WHERE (merge_dirty_seq IS NOT NULL);
CREATE INDEX battle_fights_recent_idx ON public.battle_fights USING btree (ended_at DESC);
CREATE INDEX battle_fights_user_idx ON public.battle_fights USING btree (user_id, started_at DESC);
CREATE INDEX blueprint_buildable_user_idx ON public.blueprint_buildable USING btree (user_id, item_id);
CREATE INDEX idx_characters_user_id ON public.characters USING btree (user_id);
CREATE INDEX idx_clone_names_character ON public.clone_names USING btree (user_id, character_id);
CREATE INDEX communities_directory ON public.communities USING btree (member_count DESC, lower(name), id) WHERE (listed AND (archived_at IS NULL));
CREATE INDEX communities_directory_search ON public.communities USING gin (name gin_trgm_ops) WHERE (listed AND (archived_at IS NULL));
CREATE UNIQUE INDEX communities_listed_name ON public.communities USING btree (lower(name)) WHERE (listed AND (archived_at IS NULL));
CREATE INDEX community_members_admins ON public.community_members USING btree (community_id, joined_at) WHERE ((role = 'admin'::text) AND (state = 'active'::text));
CREATE INDEX community_members_character ON public.community_members USING btree (character_id, state);
CREATE INDEX community_members_list ON public.community_members USING btree (community_id, state, lower(name), character_id);
CREATE UNIQUE INDEX community_one_leader ON public.community_members USING btree (community_id) WHERE (role = 'leader'::text);
CREATE INDEX contract_details_character_idx ON public.contract_details USING btree (character_id);
CREATE INDEX corporation_records_drain_idx ON public.corporation_records USING btree (state, priority DESC, noted_at DESC NULLS LAST);
CREATE INDEX discord_guilds_owner ON public.discord_guilds USING btree (owner_kind, owner_id);
CREATE INDEX discord_role_rules_guild ON public.discord_role_rules USING btree (guild_id);
CREATE INDEX doctrine_fit_readiness_doctrine_idx ON public.doctrine_fit_readiness USING btree (user_id, doctrine_id);
CREATE INDEX doctrine_fits_doctrine ON public.doctrine_fits USING btree (doctrine_id, id);
CREATE UNIQUE INDEX doctrines_corporation_name ON public.doctrines USING btree (corporation_id, lower(name));
CREATE UNIQUE INDEX doctrines_owner_name ON public.doctrines USING btree (owner_kind, owner_id, lower(name));
CREATE INDEX entity_names_name_trgm_idx ON public.entity_names USING gin (name gin_trgm_ops);
CREATE INDEX fit_browse_groups_parent_idx ON public.fit_browse_groups USING btree (family, parent_group_id, name);
CREATE INDEX fit_browse_types_by_group_idx ON public.fit_browse_types USING btree (market_group_id, name);
CREATE INDEX fit_browse_types_group_idx ON public.fit_browse_types USING btree (family, market_group_id, name);
CREATE INDEX idx_fit_ratings_user ON public.fit_ratings USING btree (user_id);
CREATE INDEX fleet_battle_fights_fight ON public.fleet_battle_fights USING btree (fight_id);
CREATE INDEX fleet_leaders_entity ON public.fleet_leaders USING btree (entity_kind, entity_id, period, audience, board);
CREATE INDEX fleet_leaders_place ON public.fleet_leaders USING btree (period, audience, scope_kind, scope_id, board, place);
CREATE INDEX fleet_report_state_dirty ON public.fleet_report_state USING btree (dirty_seq) WHERE (dirty_seq IS NOT NULL);
CREATE INDEX fleet_score_mails_at ON public.fleet_score_mails USING btree (at) WHERE counts;
CREATE INDEX fleet_score_pilots_flown ON public.fleet_score_pilots USING btree (flown_at);
CREATE INDEX foresight_targets_created ON public.foresight_targets USING btree (created_at);
CREATE INDEX foresight_targets_pending ON public.foresight_targets USING btree (created_at) WHERE (warmed_at IS NULL);
CREATE INDEX foresight_targets_view ON public.foresight_targets USING btree (user_id, view_key) WHERE (opened_at IS NULL);
CREATE INDEX global_notice_audit_at_idx ON public.global_notice_audit USING btree (at DESC);
CREATE INDEX global_notice_audit_user_idx ON public.global_notice_audit USING btree (user_id, at DESC);
CREATE INDEX global_notices_live_idx ON public.global_notices USING btree (ends_at) WHERE (retired_at IS NULL);
CREATE INDEX industry_bp_summary_recipe_idx ON public.industry_bp_summary USING btree (region_id, blueprint_type_id, me, bonus_bp);
CREATE INDEX idx_industry_cost_indices_fetched ON public.industry_cost_indices USING btree (fetched_at);
CREATE INDEX intel_channel_grants_target_idx ON public.intel_channel_grants USING btree (kind, target_id);
CREATE INDEX intel_channels_org_idx ON public.intel_channels USING btree (owner_kind, owner_id) WHERE (owner_kind <> ''::text);
CREATE INDEX intel_channels_owner_idx ON public.intel_channels USING btree (owner_user_id);
CREATE INDEX intel_gang_groups_group_idx ON public.intel_gang_groups USING btree (group_id);
CREATE INDEX intel_gangs_channel_open_idx ON public.intel_gangs USING btree (channel_id, closed_at, last_seen_at DESC);
CREATE INDEX intel_group_composites_channel_latest_idx ON public.intel_group_composites USING btree (channel_id, latest_at DESC);
CREATE INDEX intel_group_composites_thread_idx ON public.intel_group_composites USING btree (thread_id);
CREATE INDEX intel_pairing_codes_user_idx ON public.intel_pairing_codes USING btree (user_id);
CREATE INDEX intel_reports_channel_idx ON public.intel_reports USING btree (channel_id, id DESC);
CREATE INDEX intel_reports_channel_system_idx ON public.intel_reports USING btree (channel_id, system_id, seen_at DESC);
CREATE INDEX intel_reports_created_idx ON public.intel_reports USING btree (created_at);
CREATE INDEX intel_reports_group_idx ON public.intel_reports USING btree (group_id, seen_at);
CREATE INDEX intel_reports_pending_idx ON public.intel_reports USING btree (created_at) WHERE analysis_pending;
CREATE INDEX intel_reports_seen_idx ON public.intel_reports USING btree (seen_at);
CREATE INDEX intel_residue_calls_hash_idx ON public.intel_residue_calls USING btree (text_hash);
CREATE INDEX intel_residue_calls_report_idx ON public.intel_residue_calls USING btree (report_id, created_at DESC);
CREATE INDEX intel_residue_notes_report_idx ON public.intel_residue_notes USING btree (report_id, created_at, id);
CREATE INDEX intel_submit_labels_created ON public.intel_submit_labels USING btree (created_at);
CREATE INDEX intel_tokens_user_idx ON public.intel_tokens USING btree (user_id);
CREATE INDEX intel_watch_character_idx ON public.intel_watch USING btree (character_id);
CREATE INDEX job_manual_events_pool_idx ON public.job_manual_events USING btree (pool_kind, pool_id, job_id);
CREATE INDEX job_output_links_type_idx ON public.job_output_links USING btree (pool_kind, pool_id, type_id, at);
CREATE INDEX kill_attackers_alliance_idx ON public.kill_attackers USING btree (alliance_id, killmail_id DESC) WHERE (alliance_id > 0);
CREATE INDEX kill_attackers_char_idx ON public.kill_attackers USING btree (character_id, killmail_id DESC) WHERE (character_id > 0);
CREATE INDEX kill_entity_feed_kill_idx ON public.kill_entity_feed USING btree (killmail_id);
CREATE INDEX kill_entity_feed_page_idx ON public.kill_entity_feed USING btree (kind, entity_id, killmail_time DESC, killmail_id DESC);
CREATE INDEX kill_stats_pending_time_idx ON public.kill_stats_pending USING btree (killmail_time DESC);
CREATE INDEX killmail_details_character_idx ON public.killmail_details USING btree (character_id);
CREATE INDEX kills_ingested_idx ON public.kills USING btree (ingested_at DESC);
CREATE INDEX kills_region_idx ON public.kills USING btree (region_id, killmail_time DESC);
CREATE INDEX kills_ship_idx ON public.kills USING btree (ship_type_id, killmail_time DESC);
CREATE INDEX kills_system_idx ON public.kills USING btree (system_id, killmail_time DESC);
CREATE INDEX kills_time_idx ON public.kills USING btree (killmail_time DESC);
CREATE INDEX kills_unpriced_idx ON public.kills USING btree (killmail_time DESC) WHERE (priced_at IS NULL);
CREATE INDEX kills_victim_char_idx ON public.kills USING btree (victim_character_id, killmail_time DESC) WHERE (victim_character_id > 0);
CREATE INDEX ledger_broker_alloc_at_idx ON public.ledger_broker_alloc USING btree (owner_kind, owner_id, at);
CREATE INDEX ledger_contract_items_type_idx ON public.ledger_contract_items USING btree (owner_kind, type_id, at);
CREATE INDEX ledger_cost_basis_manual_pool_idx ON public.ledger_cost_basis_manual USING btree (pool_kind, pool_id, type_id);
CREATE INDEX ledger_job_materials_type_idx ON public.ledger_job_materials USING btree (owner_kind, type_id);
CREATE INDEX ledger_jobs_bp_at_idx ON public.ledger_jobs USING btree (owner_kind, owner_id, blueprint_type_id, at DESC);
CREATE INDEX ledger_jobs_type_idx ON public.ledger_jobs USING btree (owner_kind, owner_id, product_type_id);
CREATE INDEX ledger_journal_day_idx ON public.ledger_journal USING btree (owner_kind, owner_id, at);
CREATE INDEX ledger_order_issues_at_idx ON public.ledger_order_issues USING btree (owner_kind, owner_id, issued);
CREATE INDEX ledger_sale_tax_at_idx ON public.ledger_sale_tax USING btree (owner_kind, owner_id, at);
CREATE INDEX ledger_txns_type_idx ON public.ledger_txns USING btree (owner_kind, owner_id, type_id, at);
CREATE INDEX idx_local_fittings_draft ON public.local_fittings USING btree (user_id, is_draft) WHERE is_draft;
CREATE INDEX idx_local_fittings_public ON public.local_fittings USING btree (is_public, updated_at DESC) WHERE is_public;
CREATE INDEX idx_local_fittings_public_browse ON public.local_fittings USING btree (is_public, updated_at DESC, id DESC) WHERE (is_public AND (NOT is_draft));
CREATE INDEX idx_local_fittings_user ON public.local_fittings USING btree (user_id, updated_at DESC, id DESC);
CREATE INDEX local_fittings_anon_expiry_idx ON public.local_fittings USING btree (last_viewed_at) WHERE is_anonymous;
CREATE INDEX local_fittings_created_idx ON public.local_fittings USING btree (created_at);
CREATE UNIQUE INDEX local_fittings_share_token_idx ON public.local_fittings USING btree (share_token) WHERE (share_token <> ''::text);
CREATE INDEX lp_balance_samples_day_idx ON public.lp_balance_samples USING btree (character_id, sampled_at);
CREATE INDEX lp_offer_requirements_type_idx ON public.lp_offer_requirements USING btree (type_id);
CREATE INDEX lp_offer_values_rank_buy_idx ON public.lp_offer_values USING btree (region_id, isk_per_lp_buy DESC NULLS LAST);
CREATE INDEX lp_offer_values_rank_idx ON public.lp_offer_values USING btree (region_id, isk_per_lp_sell DESC NULLS LAST);
CREATE INDEX lp_offers_type_idx ON public.lp_offers USING btree (type_id);
CREATE INDEX lp_purchases_char_idx ON public.lp_purchases USING btree (character_id, corporation_id, to_at);
CREATE INDEX lp_sale_links_type_idx ON public.lp_sale_links USING btree (pool_kind, pool_id, type_id, at);
CREATE UNIQUE INDEX market_baskets_preset_idx ON public.market_baskets USING btree (preset_key) WHERE (user_id IS NULL);
CREATE INDEX market_baskets_region_idx ON public.market_baskets USING btree (region_id);
CREATE INDEX market_baskets_user_idx ON public.market_baskets USING btree (user_id);
CREATE INDEX market_best_beats_pair_idx ON public.market_best_beats USING btree (location_id, type_id, is_buy_order, at);
CREATE INDEX market_changes_region_day_idx ON public.market_changes USING btree (region_id, day DESC);
CREATE INDEX market_changes_type_idx ON public.market_changes USING btree (type_id, day DESC);
CREATE INDEX market_history_wants_requested_idx ON public.market_history_wants USING btree (last_requested_at DESC);
CREATE INDEX idx_market_item_price_daily_date_region ON public.market_item_price_daily USING btree (price_date, region_id);
CREATE INDEX idx_market_item_prices_type ON public.market_item_prices USING btree (type_id, region_id);
CREATE INDEX idx_market_region_stats_type ON public.market_region_stats USING btree (type_id, region_id);
CREATE INDEX market_region_stats_isk_idx ON public.market_region_stats USING btree (region_id, isk_traded_7d DESC);
CREATE INDEX market_region_stats_daily_region_day_idx ON public.market_region_stats_daily USING btree (region_id, day);
CREATE INDEX market_sector_heat_rank_idx ON public.market_sector_heat USING btree (region_id, sector, rank);
CREATE INDEX idx_market_station_leaderboard_orders ON public.market_station_leaderboard USING btree (open_orders DESC, open_value DESC, location_id);
CREATE INDEX idx_market_station_leaderboard_region ON public.market_station_leaderboard USING btree (region_id, location_id);
CREATE INDEX idx_market_station_leaderboard_region_orders ON public.market_station_leaderboard USING btree (region_id, open_orders DESC, open_value DESC, location_id);
CREATE INDEX idx_market_station_leaderboard_region_value ON public.market_station_leaderboard USING btree (region_id, open_value DESC, open_orders DESC, location_id);
CREATE INDEX idx_market_station_leaderboard_value ON public.market_station_leaderboard USING btree (open_value DESC, open_orders DESC, location_id);
CREATE INDEX idx_market_station_stats_region ON public.market_station_stats USING btree (region_id, type_id);
CREATE INDEX idx_market_station_stats_type ON public.market_station_stats USING btree (type_id, region_id);
CREATE INDEX market_stats_fallback_type_idx ON public.market_stats_fallback USING btree (type_id, region_id);
CREATE INDEX idx_market_sweep_orders_agg ON public.market_sweep_orders USING btree (region_id, type_id, is_buy_order, price);
CREATE INDEX notifications_user_recent ON public.notifications USING btree (user_id, id DESC);
CREATE INDEX notifications_user_unread ON public.notifications USING btree (user_id, kind) WHERE (read_at IS NULL);
CREATE INDEX op_attendance_character ON public.op_attendance USING btree (character_id);
CREATE INDEX op_battle_consent_character ON public.op_battle_consent USING btree (character_id, op_id);
CREATE INDEX op_battle_consent_user ON public.op_battle_consent USING btree (user_id);
CREATE INDEX op_commanders_character ON public.op_commanders USING btree (character_id, op_id);
CREATE INDEX op_invites_pending ON public.op_invites USING btree (queued_at) WHERE ((sent_at IS NULL) AND (failed_at IS NULL));
CREATE UNIQUE INDEX op_member_one_role ON public.op_member_tags USING btree (op_id, character_id) WHERE (kind = 'role'::text);
CREATE INDEX op_member_tags_character ON public.op_member_tags USING btree (character_id);
CREATE INDEX op_signups_character ON public.op_signups USING btree (character_id, op_id);
CREATE INDEX ops_capture_window ON public.ops USING btree (starts_at, id) WHERE ((cancelled_at IS NULL) AND (fc_character_id <> 0));
CREATE INDEX ops_corporation_start ON public.ops USING btree (corporation_id, starts_at);
CREATE INDEX ops_doctrine_snapshot_due ON public.ops USING btree (starts_at, id) WHERE ((doctrine_id <> 0) AND (doctrine_snapshot_at IS NULL));
CREATE INDEX ops_fc_character ON public.ops USING btree (fc_character_id) WHERE (fc_character_id <> 0);
CREATE INDEX ops_owner_start ON public.ops USING btree (owner_kind, owner_id, starts_at);
CREATE INDEX ops_public_start ON public.ops USING btree (starts_at, id) WHERE ((visibility = 'public'::text) AND (cancelled_at IS NULL));
CREATE UNIQUE INDEX ops_share_token ON public.ops USING btree (share_token) WHERE (share_token IS NOT NULL);
CREATE INDEX idx_order_lifecycle_character_closed ON public.order_lifecycle USING btree (character_id, closed_at);
CREATE INDEX order_lifecycle_beaten_idx ON public.order_lifecycle USING btree (character_id) WHERE ((beaten_now = 1) AND (closed_at IS NULL));
CREATE INDEX order_lifecycle_id_idx ON public.order_lifecycle USING btree (id);
CREATE INDEX org_group_members_character ON public.org_group_members USING btree (character_id);
CREATE UNIQUE INDEX org_groups_owner_name ON public.org_groups USING btree (owner_kind, owner_id, lower(name));
CREATE INDEX pi_plans_user_idx ON public.pi_plans USING btree (user_id, created_at DESC);
CREATE INDEX pilot_activity_applied_time_idx ON public.pilot_activity_applied USING btree (killmail_time);
CREATE INDEX pilot_activity_profiles_mend_idx ON public.pilot_activity_profiles USING btree (last_active_at DESC NULLS LAST) WHERE (mended_at IS NULL);
CREATE INDEX pilot_records_drain_idx ON public.pilot_records USING btree (state, priority DESC, noted_at DESC NULLS LAST);
CREATE INDEX pub_contract_bids_contract_idx ON public.pub_contract_bids USING btree (contract_id);
CREATE INDEX pub_contract_items_contract_idx ON public.pub_contract_items USING btree (contract_id);
CREATE INDEX pub_contract_items_item_idx ON public.pub_contract_items USING btree (item_id) WHERE (item_id IS NOT NULL);
CREATE INDEX pub_contract_items_type_idx ON public.pub_contract_items USING btree (type_id, is_included);
CREATE INDEX pub_contracts_appraisal_due_idx ON public.pub_contracts USING btree (priced_at) WHERE (items_state = 'stored'::text);
CREATE INDEX pub_contracts_buy_due_idx ON public.pub_contracts USING btree (contract_id) WHERE ((items_state = 'stored'::text) AND (departed_at IS NULL) AND (offered_buy IS NULL));
CREATE INDEX pub_contracts_cost_due_idx ON public.pub_contracts USING btree (contract_id) WHERE ((items_state = 'stored'::text) AND (departed_at IS NULL) AND (offered_cost IS NULL));
CREATE INDEX pub_contracts_deal_idx ON public.pub_contracts USING btree (deal_ratio) WHERE (deal_ratio IS NOT NULL);
CREATE INDEX pub_contracts_departed_idx ON public.pub_contracts USING btree (region_id, departed_at) WHERE (departed_at IS NOT NULL);
CREATE INDEX pub_contracts_issued_idx ON public.pub_contracts USING btree (date_issued DESC, contract_id DESC);
CREATE INDEX pub_contracts_issuer_corp_idx ON public.pub_contracts USING btree (issuer_corporation_id);
CREATE INDEX pub_contracts_issuer_idx ON public.pub_contracts USING btree (issuer_id);
CREATE INDEX pub_contracts_items_stored_idx ON public.pub_contracts USING btree (items_stored_at) WHERE (items_stored_at IS NOT NULL);
CREATE INDEX pub_contracts_live_idx ON public.pub_contracts USING btree (contract_id) WHERE (departed_at IS NULL);
CREATE INDEX pub_contracts_pending_items_idx ON public.pub_contracts USING btree (first_seen, contract_id) WHERE (items_state = 'pending'::text);
CREATE INDEX pub_contracts_pending_newest_idx ON public.pub_contracts USING btree (date_issued DESC, contract_id DESC) WHERE (items_state = 'pending'::text);
CREATE INDEX pub_contracts_price_idx ON public.pub_contracts USING btree (price);
CREATE INDEX pub_contracts_region_cycle_idx ON public.pub_contracts USING btree (region_id, last_cycle) WHERE (departed_at IS NULL);
CREATE INDEX pub_contracts_region_expiry_idx ON public.pub_contracts USING btree (region_id, date_expired);
CREATE INDEX pub_contracts_start_location_idx ON public.pub_contracts USING btree (start_location_id);
CREATE INDEX pub_contracts_strong_deal_idx ON public.pub_contracts USING btree (deal_ratio) WHERE ((departed_at IS NULL) AND (deal_ratio IS NOT NULL) AND (deal_evidence = ANY (ARRAY['order_book'::text, 'confirmed_sale'::text, 'likely_sale'::text, 'abyssal'::text])));
CREATE INDEX pub_contracts_title_trgm_idx ON public.pub_contracts USING gin (title gin_trgm_ops);
CREATE INDEX pulse_events_recent ON public.pulse_events USING btree (corp_id, at DESC);
CREATE INDEX push_subscriptions_user ON public.push_subscriptions USING btree (user_id);
CREATE INDEX idx_restock_targets_user ON public.restock_targets USING btree (user_id);
CREATE INDEX scans_created_idx ON public.scans USING btree (created_at);
CREATE INDEX scans_group_idx ON public.scans USING btree (group_id, created_at) WHERE (group_id <> ''::text);
CREATE INDEX scans_system_idx ON public.scans USING btree (system_id, created_at DESC) WHERE (system_id > 0);
CREATE INDEX scans_user_idx ON public.scans USING btree (user_id, created_at DESC) WHERE (user_id > 0);
CREATE INDEX sde_blueprint_materials_material_idx ON public.sde_blueprint_materials USING btree (material_type_id);
CREATE INDEX idx_sde_blueprints_product ON public.sde_blueprints USING btree (product_type_id);
CREATE INDEX sde_celestials_system_idx ON public.sde_celestials USING btree (system_id);
CREATE INDEX sde_dbuff_modifiers_dbuff_idx ON public.sde_dbuff_modifiers USING btree (dbuff_id);
CREATE INDEX idx_sde_effect_modifiers_effect ON public.sde_effect_modifiers USING btree (effect_id);
CREATE INDEX sde_invention_product_idx ON public.sde_invention USING btree (product_type_id);
CREATE INDEX idx_sde_market_groups_name ON public.sde_market_groups USING btree (name);
CREATE INDEX idx_sde_market_groups_parent ON public.sde_market_groups USING btree (parent_group_id, name);
CREATE INDEX sde_meta_types_parent_idx ON public.sde_meta_types USING btree (parent_type_id);
CREATE INDEX idx_sde_requirements_skill ON public.sde_requirements USING btree (skill_type_id);
CREATE INDEX sde_stations_system_idx ON public.sde_stations USING btree (system_id);
CREATE INDEX sde_systems_lower_name_idx ON public.sde_systems USING btree (lower(name));
CREATE INDEX sde_traits_type_idx ON public.sde_traits USING btree (type_id);
CREATE INDEX idx_sde_type_attributes_attr ON public.sde_type_attributes USING btree (attribute_id, type_id);
CREATE INDEX idx_sde_type_effects_effect ON public.sde_type_effects USING btree (effect_id);
CREATE INDEX idx_sde_types_marketable ON public.sde_types USING btree (market_group_id, published, name);
CREATE INDEX idx_sde_types_name ON public.sde_types USING btree (name);
CREATE INDEX sde_variations_root_idx ON public.sde_variations USING btree (root_type_id);
CREATE INDEX sessions_expiry_idx ON public.sessions USING btree (expiry);
CREATE INDEX idx_skill_plans_user_char ON public.skill_plans USING btree (user_id, character_id);
CREATE INDEX sov_campaigns_system_idx ON public.sov_campaigns USING btree (system_id);
CREATE INDEX sov_changes_at_idx ON public.sov_changes USING btree (changed_at DESC);
CREATE INDEX sov_changes_new_alliance_idx ON public.sov_changes USING btree (new_alliance_id, changed_at DESC) WHERE (new_alliance_id > 0);
CREATE INDEX sov_changes_old_alliance_idx ON public.sov_changes USING btree (old_alliance_id, changed_at DESC) WHERE (old_alliance_id > 0);
CREATE INDEX sov_changes_system_idx ON public.sov_changes USING btree (system_id, changed_at DESC);
CREATE INDEX sov_fight_kills_page_idx ON public.sov_fight_kills USING btree (campaign_id, killmail_time DESC, killmail_id DESC);
CREATE INDEX sov_fight_kills_time_idx ON public.sov_fight_kills USING btree (killmail_time DESC, killmail_id DESC);
CREATE INDEX sov_fights_ended_idx ON public.sov_fights USING btree (ended_at DESC) WHERE (ended_at IS NOT NULL);
CREATE INDEX sov_fights_open_idx ON public.sov_fights USING btree (ended_at);
CREATE UNIQUE INDEX srp_policies_one_default ON public.srp_policies USING btree (owner_kind, owner_id) WHERE is_default;
CREATE UNIQUE INDEX srp_policies_owner_name ON public.srp_policies USING btree (owner_kind, owner_id, lower(name));
CREATE INDEX srp_requests_character ON public.srp_requests USING btree (character_id, created_at);
CREATE INDEX srp_requests_corporation ON public.srp_requests USING btree (corporation_id, status, created_at);
CREATE INDEX srp_requests_op ON public.srp_requests USING btree (op_id, created_at);
CREATE INDEX srp_requests_owner ON public.srp_requests USING btree (owner_kind, owner_id, status, created_at);
CREATE INDEX srp_requests_user ON public.srp_requests USING btree (user_id, created_at);
CREATE INDEX stats_backlogs_kind_idx ON public.stats_backlogs USING btree (backlog, cycle_at DESC);
CREATE INDEX stats_cycle_phases_at_idx ON public.stats_cycle_phases USING btree (cycle_at);
CREATE INDEX stats_usage_hourly_audience_idx ON public.stats_usage_hourly USING btree (audience, hour);
CREATE INDEX stats_usage_minute_audience_idx ON public.stats_usage_minute USING btree (audience, minute);
CREATE INDEX structure_probes_asked_at ON public.structure_probes USING btree (asked_at);
CREATE INDEX swarm_applied_signer ON public.swarm_applied USING btree (signer, applied_at);
CREATE INDEX swarm_peers_seen ON public.swarm_peers USING btree (last_seen);
CREATE INDEX swarm_staging_order ON public.swarm_staging USING btree (deferrals, received_at);
CREATE INDEX system_activity_hours_hour_idx ON public.system_activity_hours USING btree (hour);
CREATE INDEX system_sovereignty_alliance_idx ON public.system_sovereignty USING btree (alliance_id) WHERE (alliance_id > 0);
CREATE INDEX system_sovereignty_claimed_idx ON public.system_sovereignty USING btree (claimed_since DESC) WHERE (alliance_id > 0);
CREATE INDEX system_sovereignty_vuln_idx ON public.system_sovereignty USING btree (vuln_end) WHERE (alliance_id > 0);
CREATE INDEX trade_realized_day_idx ON public.trade_realized USING btree (owner_kind, owner_id, day);
CREATE INDEX trade_realized_pool_idx ON public.trade_realized USING btree (pool_kind, pool_id, type_id);
CREATE INDEX true_value_contract_observations_type_idx ON public.true_value_contract_observations USING btree (type_id, vanished_at);
CREATE INDEX tv_obs_bp_issuer_idx ON public.true_value_contract_observations USING btree (issuer_id, type_id, is_copy, runs, me, te, first_seen_at) WHERE ((shape = ANY (ARRAY['bp_copy'::text, 'bp_research'::text])) AND (issuer_id > 0));
CREATE INDEX tv_obs_bp_live_idx ON public.true_value_contract_observations USING btree (contract_id) WHERE ((shape = ANY (ARRAY['bp_copy'::text, 'bp_research'::text])) AND (vanished_at IS NULL));
CREATE INDEX tv_obs_bp_vanished_idx ON public.true_value_contract_observations USING btree (vanished_at) WHERE ((shape = ANY (ARRAY['bp_copy'::text, 'bp_research'::text])) AND (vanished_at IS NOT NULL));
CREATE INDEX tv_obs_bp_variant_idx ON public.true_value_contract_observations USING btree (type_id, is_copy, runs, me, te, vanished_at) WHERE (shape = ANY (ARRAY['bp_copy'::text, 'bp_research'::text]));
CREATE INDEX true_values_daily_day_idx ON public.true_values_daily USING btree (day);
CREATE UNIQUE INDEX typing_guesses_current ON public.typing_guesses USING btree (box, kind, entity_id, region_id) WHERE (superseded_at IS NULL);
CREATE INDEX typing_guesses_entity ON public.typing_guesses USING btree (kind, entity_id, region_id, noted_at);
CREATE INDEX typing_guesses_noted ON public.typing_guesses USING btree (noted_at);
CREATE INDEX typing_guesses_open_idx ON public.typing_guesses USING btree (kind, entity_id, region_id) WHERE (hit_at IS NULL);
CREATE INDEX user_appraisals_anon_expiry_idx ON public.user_appraisals USING btree (last_viewed_at) WHERE is_anonymous;
CREATE INDEX user_appraisals_created_idx ON public.user_appraisals USING btree (created_at);
CREATE UNIQUE INDEX user_appraisals_share_token_idx ON public.user_appraisals USING btree (share_token);
CREATE INDEX user_appraisals_user_idx ON public.user_appraisals USING btree (user_id, id DESC);
CREATE INDEX user_industry_facilities_user_idx ON public.user_industry_facilities USING btree (user_id, activity);
CREATE INDEX users_delete_after_idx ON public.users USING btree (delete_after) WHERE (delete_after IS NOT NULL);
CREATE INDEX webauthn_credentials_user_idx ON public.webauthn_credentials USING btree (user_id);
CREATE INDEX webauthn_events_user_idx ON public.webauthn_events USING btree (user_id, created_at DESC);
CREATE INDEX webauthn_recovery_codes_user_idx ON public.webauthn_recovery_codes USING btree (user_id);

CREATE OR REPLACE FUNCTION public.battle_fight_gone_mark_fleets()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    INSERT INTO fleet_report_state (op_id, dirty_seq)
    SELECT g.op_id, nextval('fleet_report_seq')
    FROM (
        SELECT DISTINCT b.op_id
        FROM fleet_battle_fights l
        JOIN fleet_battles b ON b.id = l.fleet_battle_id
        WHERE l.fight_id = OLD.id
    ) g
    ON CONFLICT (op_id) DO UPDATE SET dirty_seq = excluded.dirty_seq;
    RETURN OLD;
END;
$function$;

CREATE OR REPLACE FUNCTION public.characters_release_community()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF EXISTS (
        SELECT 1 FROM verified_pilots v
        WHERE v.character_id = OLD.character_id
          AND v.owner_hash <> '' AND OLD.owner_hash <> '' AND v.owner_hash <> OLD.owner_hash
    ) THEN
        RETURN OLD;
    END IF;
    PERFORM release_community_character(OLD.character_id);
    RETURN OLD;
END;
$function$;

CREATE OR REPLACE FUNCTION public.community_members_changed()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
DECLARE
    was_active  BOOLEAN := TG_OP <> 'INSERT' AND OLD.state = 'active';
    is_active   BOOLEAN := TG_OP <> 'DELETE' AND NEW.state = 'active';
    was_pending BOOLEAN := TG_OP <> 'INSERT' AND OLD.state = 'pending';
    is_pending  BOOLEAN := TG_OP <> 'DELETE' AND NEW.state = 'pending';
    target      BIGINT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target := OLD.community_id;
    ELSE
        target := NEW.community_id;
    END IF;
    IF was_active <> is_active OR was_pending <> is_pending THEN
        UPDATE communities SET
            member_count  = member_count + is_active::int - was_active::int,
            pending_count = pending_count + is_pending::int - was_pending::int
        WHERE id = target;
    END IF;
    IF was_active AND NOT is_active THEN
        DELETE FROM org_group_members m
        USING org_groups g
        WHERE m.group_id = g.id
          AND g.owner_kind = 'community'
          AND g.owner_id = OLD.community_id
          AND m.character_id = OLD.character_id;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.corp_permissions_to_owner()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM owner_permissions
        WHERE owner_kind = 'corporation' AND owner_id = OLD.corporation_id AND permission = OLD.permission;
        RETURN OLD;
    END IF;
    INSERT INTO owner_permissions (owner_kind, owner_id, permission, kind, ref, updated_by, updated_at)
    VALUES ('corporation', NEW.corporation_id, NEW.permission, NEW.kind, NEW.ref, NEW.updated_by, NEW.updated_at)
    ON CONFLICT (owner_kind, owner_id, permission) DO UPDATE SET
        kind       = excluded.kind,
        ref        = excluded.ref,
        updated_by = excluded.updated_by,
        updated_at = excluded.updated_at;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.doctrines_owner_columns()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF NEW.owner_kind = 'corporation' THEN
        NEW.owner_id := NEW.corporation_id;
    ELSE
        NEW.corporation_id := -NEW.id;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.op_signups_counted()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
DECLARE
    was_yes   BOOLEAN := TG_OP <> 'INSERT' AND OLD.response = 'yes';
    is_yes    BOOLEAN := TG_OP <> 'DELETE' AND NEW.response = 'yes';
    was_maybe BOOLEAN := TG_OP <> 'INSERT' AND OLD.response = 'maybe';
    is_maybe  BOOLEAN := TG_OP <> 'DELETE' AND NEW.response = 'maybe';
    target    BIGINT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target := OLD.op_id;
    ELSE
        target := NEW.op_id;
    END IF;
    IF was_yes <> is_yes OR was_maybe <> is_maybe THEN
        UPDATE ops SET
            coming_count = coming_count + is_yes::int - was_yes::int,
            maybe_count  = maybe_count + is_maybe::int - was_maybe::int
        WHERE id = target;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.ops_doctrine_state()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF NEW.doctrine_id = 0 AND NEW.doctrine = '' THEN
        NEW.doctrine_mode := 'none';
    ELSIF NEW.doctrine_mode = 'none' THEN
        NEW.doctrine_mode := 'suggested';
    END IF;
    IF TG_OP = 'UPDATE' AND (NEW.doctrine_id <> OLD.doctrine_id OR NEW.starts_at > now()) THEN
        NEW.doctrine_snapshot := NULL;
        NEW.doctrine_snapshot_ships := '{}';
        NEW.doctrine_snapshot_at := NULL;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.ops_owner_from_corporation()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF NEW.owner_kind = 'corporation' THEN
        NEW.owner_id := NEW.corporation_id;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION public.org_group_members_counted()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF TG_OP = 'INSERT' THEN
        UPDATE org_groups SET member_count = member_count + 1 WHERE id = NEW.group_id;
        RETURN NEW;
    END IF;
    UPDATE org_groups SET member_count = member_count - 1 WHERE id = OLD.group_id;
    RETURN OLD;
END;
$function$;

CREATE OR REPLACE FUNCTION public.public_fit_mean()
 RETURNS double precision
 LANGUAGE sql
 STABLE
AS $function$
  SELECT COALESCE(AVG(CASE WHEN pf.rating_count > 0 THEN pf.rating_sum::float8 / pf.rating_count END), 3)
  FROM local_fittings pf WHERE pf.is_public AND NOT pf.is_draft
$function$;

CREATE OR REPLACE FUNCTION public.public_fit_rank(rating_sum bigint, rating_count bigint, mean double precision)
 RETURNS double precision
 LANGUAGE sql
 IMMUTABLE
AS $function$
  SELECT (rating_sum + 5 * mean) / (rating_count + 5)
$function$;

CREATE OR REPLACE FUNCTION public.release_community_character(pilot bigint)
 RETURNS void
 LANGUAGE plpgsql
AS $function$
DECLARE
    led   BIGINT[];
    owned BIGINT;
    heir  BIGINT;
BEGIN
    SELECT COALESCE(array_agg(community_id), '{}') INTO led
    FROM community_members
    WHERE character_id = pilot AND role = 'leader';

    DELETE FROM community_members WHERE character_id = pilot AND state <> 'banned';

    FOREACH owned IN ARRAY led LOOP
        SELECT m.character_id INTO heir
        FROM community_members m
        JOIN characters c ON c.character_id = m.character_id AND c.link_state = 'ok'
        JOIN verified_pilots v ON v.character_id = m.character_id
        WHERE m.community_id = owned AND m.role = 'admin' AND m.state = 'active'
          AND (v.owner_hash = '' OR c.owner_hash = '' OR v.owner_hash = c.owner_hash)
        ORDER BY m.joined_at, m.character_id
        LIMIT 1;
        IF FOUND THEN
            UPDATE community_members SET role = 'leader'
            WHERE community_id = owned AND character_id = heir;
        ELSE
            UPDATE communities SET archived_at = now()
            WHERE id = owned AND archived_at IS NULL;
        END IF;
    END LOOP;

    DELETE FROM op_signups WHERE character_id = pilot AND user_id IS NULL;
    DELETE FROM op_commanders WHERE character_id = pilot;
    DELETE FROM op_member_tags WHERE character_id = pilot;
    DELETE FROM verified_pilots WHERE character_id = pilot;
END;
$function$;

CREATE OR REPLACE FUNCTION public.srp_requests_owner_columns()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
BEGIN
    IF NEW.owner_kind = 'corporation' AND NEW.corporation_id <> 0 THEN
        NEW.owner_id := NEW.corporation_id;
    END IF;
    IF NEW.user_id IS NULL THEN
        NEW.corporation_id := 0;
    END IF;
    IF NEW.handled_at IS NOT NULL AND NEW.answered_at IS NULL THEN
        NEW.answered_at := NEW.handled_at;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF OLD.user_id IS NOT NULL AND NEW.user_id IS NULL THEN
            NEW.note := '';
        END IF;
        IF OLD.status = 'paid' AND NEW.status <> 'paid' THEN
            NEW.previous_payout := OLD.payout;
        END IF;
    END IF;
    RETURN NEW;
END;
$function$;

CREATE TRIGGER battle_fight_gone_mark_fleets BEFORE DELETE ON public.battle_fights FOR EACH ROW EXECUTE FUNCTION battle_fight_gone_mark_fleets();
CREATE TRIGGER characters_release_community AFTER DELETE ON public.characters FOR EACH ROW EXECUTE FUNCTION characters_release_community();
CREATE TRIGGER community_members_changed AFTER INSERT OR DELETE OR UPDATE ON public.community_members FOR EACH ROW EXECUTE FUNCTION community_members_changed();
CREATE TRIGGER corp_permissions_to_owner AFTER INSERT OR DELETE OR UPDATE ON public.corp_permissions FOR EACH ROW EXECUTE FUNCTION corp_permissions_to_owner();
CREATE TRIGGER doctrines_owner_columns BEFORE INSERT OR UPDATE OF owner_kind, owner_id, corporation_id ON public.doctrines FOR EACH ROW EXECUTE FUNCTION doctrines_owner_columns();
CREATE TRIGGER op_signups_counted AFTER INSERT OR DELETE OR UPDATE ON public.op_signups FOR EACH ROW EXECUTE FUNCTION op_signups_counted();
CREATE TRIGGER ops_doctrine_state BEFORE INSERT OR UPDATE OF doctrine, doctrine_id, doctrine_mode, starts_at ON public.ops FOR EACH ROW EXECUTE FUNCTION ops_doctrine_state();
CREATE TRIGGER ops_owner_from_corporation BEFORE INSERT OR UPDATE OF owner_kind, owner_id, corporation_id ON public.ops FOR EACH ROW EXECUTE FUNCTION ops_owner_from_corporation();
CREATE TRIGGER org_group_members_counted AFTER INSERT OR DELETE ON public.org_group_members FOR EACH ROW EXECUTE FUNCTION org_group_members_counted();
CREATE TRIGGER srp_requests_owner_columns BEFORE INSERT OR UPDATE OF owner_kind, owner_id, corporation_id, user_id, handled_at, status ON public.srp_requests FOR EACH ROW EXECUTE FUNCTION srp_requests_owner_columns();

INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '73', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '84', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_armor_repairer', '1795', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '68', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '73', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ancillary_shield_booster', '1795', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_plate', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_plate', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_plate', '796', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_plate', '1159', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_repair_unit', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_repair_unit', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_repair_unit', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_repair_unit', '73', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('armor_repair_unit', '84', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ballistic_control_system', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ballistic_control_system', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('ballistic_control_system', '213', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('capacitor_battery', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('capacitor_battery', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('capacitor_battery', '67', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('capacitor_battery', '2267', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '9', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '37', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '158', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '160', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '263', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('combat_drone', '265', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '974', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '975', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '976', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('damage_control', '977', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_control_range_module', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_control_range_module', '459', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_damage_modules', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_damage_modules', '1255', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_navigation_computer', '20', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_navigation_computer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '349', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '351', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '767', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '847', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_enhancer', '848', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '349', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '351', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '767', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '847', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('drone_tracking_modules', '848', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_neutralizer', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_neutralizer', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_neutralizer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_neutralizer', '54', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_neutralizer', '97', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_nosferatu', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_nosferatu', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_nosferatu', '54', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('energy_nosferatu', '90', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('entropic_radiation_sink', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('entropic_radiation_sink', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('entropic_radiation_sink', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '2335', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '2336', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '2337', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('fighter_support_unit', '2338', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '5967', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('frequency_mining_laser', '5969', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_harvesters', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gas_cloud_scoops', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gyrostabilizer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gyrostabilizer', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('gyrostabilizer', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('heat_sink', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('heat_sink', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('heat_sink', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('magnetic_field_stabilizer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('magnetic_field_stabilizer', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('magnetic_field_stabilizer', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '37', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_drone', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '5967', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('mining_laser', '5969', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('propulsion_module', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('propulsion_module', '20', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('propulsion_module', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('propulsion_module', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('propulsion_module', '554', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '54', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '84', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('remote_armor_repairer', '2044', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_booster', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_booster', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_booster', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_booster', '68', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_booster', '73', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_extender', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_extender', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_extender', '72', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('shield_extender', '983', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('siege_module', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('siege_module', '2306', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('siege_module', '2307', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('siege_module', '2346', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('siege_module', '2347', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '99', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '114', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '116', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '117', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('smart_bomb', '118', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('stasis_web', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('stasis_web', '20', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('stasis_web', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('stasis_web', '54', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '30', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '54', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '73', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '77', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '3153', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '3154', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '5967', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('strip_miner', '5969', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('vorton_projector_upgrade', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('vorton_projector_upgrade', '64', '1', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('vorton_projector_upgrade', '204', '0.5', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('warp_scrambler', '6', '0.25', 'false');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('warp_scrambler', '50', '0.5', 'true');
INSERT INTO "abyssal_family_weights" ("family", "attribute_id", "weight", "penalty_only") VALUES ('warp_scrambler', '54', '1', 'false');

INSERT INTO "kill_archive_restore_state" ("id", "day", "done_at") VALUES ('1', NULL, NULL);

INSERT INTO "kill_feed_backfill_state" ("id", "cursor_time", "cursor_id", "done_at") VALUES ('1', '1970-01-01 00:00:00+00', '0', NULL);

INSERT INTO "kill_stats_rebuild_state" ("id", "cursor", "started_at", "done_at") VALUES ('1', '0', NULL, NULL);

INSERT INTO "market_baskets" ("id", "user_id", "preset_key", "name", "region_id", "created_at", "updated_at") OVERRIDING SYSTEM VALUE VALUES ('1', NULL, 'minerals', 'Minerals', '10000002', now(), now());
INSERT INTO "market_baskets" ("id", "user_id", "preset_key", "name", "region_id", "created_at", "updated_at") OVERRIDING SYSTEM VALUE VALUES ('2', NULL, 'ice', 'Ice products', '10000002', now(), now());
INSERT INTO "market_baskets" ("id", "user_id", "preset_key", "name", "region_id", "created_at", "updated_at") OVERRIDING SYSTEM VALUE VALUES ('3', NULL, 'fuel', 'Fuel blocks', '10000002', now(), now());
INSERT INTO "market_baskets" ("id", "user_id", "preset_key", "name", "region_id", "created_at", "updated_at") OVERRIDING SYSTEM VALUE VALUES ('4', NULL, 'moon_r4', 'Moon materials (R4)', '10000002', now(), now());

INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '34', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '35', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '36', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '37', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '38', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '39', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '40', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('1', '11399', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '16272', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '16273', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '16274', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '16275', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '17887', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '17888', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('2', '17889', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('3', '4051', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('3', '4246', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('3', '4247', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('3', '4312', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('4', '16633', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('4', '16634', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('4', '16635', '1');
INSERT INTO "market_basket_items" ("basket_id", "type_id", "quantity") VALUES ('4', '16636', '1');

SELECT setval('market_baskets_id_seq', 4, true);
