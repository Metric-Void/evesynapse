-- Skill requirements by blueprint activity (Epic 1, Skill Check).
--
-- The planner tables (sde_blueprints, sde_blueprint_skills) carry only
-- the manufacturing/reaction activity: one row per blueprint, with a
-- main product. CCP's blueprints file lists every activity separately,
-- each with an optional skills array: copying, ME and TE research ask
-- for their own skills (Metallurgy, Research), and a formula carries
-- only reaction skills. These tables keep the whole shape, keyed by
-- (blueprint type, activity), independent of any main product: an
-- activity that is present is supported, whether or not it lists
-- skills, and one that is absent was never supported. The legacy
-- planner tables keep their rows and consumers untouched.
CREATE TABLE IF NOT EXISTS sde_blueprint_activities (
    blueprint_type_id BIGINT NOT NULL,
    -- The SDE's own activity keys: manufacturing, copying,
    -- research_material, research_time, invention, reaction.
    activity TEXT NOT NULL,
    -- The activity's base seconds per run, 0 when the dump omitted it.
    time BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (blueprint_type_id, activity)
);

CREATE TABLE IF NOT EXISTS sde_blueprint_activity_skills (
    blueprint_type_id BIGINT NOT NULL,
    activity TEXT NOT NULL,
    skill_type_id BIGINT NOT NULL,
    level BIGINT NOT NULL,
    PRIMARY KEY (blueprint_type_id, activity, skill_type_id)
);
