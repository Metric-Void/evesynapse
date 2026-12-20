-- Step 7 test fixture (moved from internal/app/pipeline_step7_test.go).
--
-- SOURCE SDE: Tranquility public SDE release 20261217T111834Z, build 3857798,
-- import version 29. The public rows below are all 17 published unrefined
-- reaction pairs (including single-output Unrefined Fluxed Condensates 29659),
-- their formula/product/input types, blueprint materials, reprocessing edges
-- and portion sizes.
--
-- PRICE FIXTURES: market_item_prices.mark (The Forge Mark), guide_prices
-- adjusted prices and market_station_stats rows are captured fixture values
-- from the same import for deterministic HTTP rendering. They are not live
-- quotes and Jita station quotes are intentionally separate from the Mark.
--
-- SYNTHETIC TEST-ONLY MARKERS (not SDE data):
--   * sde_types 93001..93004 and blueprints 93002/93004 below are synthetic
--     parent recipes used to exercise Neo Mercurite as an intermediate.
--   * The separate fee/pair fixture 94101..94105 remains in Go as step7FeeSDE.
-- TYPES
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (4051,'Nitrogen Fuel Block',1136,1), (4246,'Hydrogen Fuel Block',1136,1), (4247,'Helium Fuel Block',1136,1), (4312,'Oxygen Fuel Block',1136,1),
 (16633,'Hydrocarbons',427,1), (16634,'Atmospheric Gases',427,1), (16635,'Evaporite Deposits',427,1), (16636,'Silicates',427,1),
 (16637,'Tungsten',427,1), (16638,'Titanium',427,1), (16639,'Scandium',427,1), (16640,'Cobalt',427,1),
 (16641,'Chromium',427,1), (16642,'Vanadium',427,1), (16643,'Cadmium',427,1), (16644,'Platinum',427,1),
 (16646,'Mercury',427,1), (16647,'Caesium',427,1), (16648,'Hafnium',427,1), (16649,'Technetium',427,1),
 (16650,'Dysprosium',427,1), (16651,'Neodymium',427,1), (16652,'Promethium',427,1), (16653,'Thulium',427,1),
 (16654,'Titanium Chromide',428,1), (16655,'Crystallite Alloy',428,1), (16656,'Fernite Alloy',428,1), (16657,'Rolled Tungsten Alloy',428,1),
 (16662,'Platinum Technite',428,1), (16663,'Caesarium Cadmide',428,1), (16664,'Solerium',428,1), (16665,'Hexite',428,1),
 (16666,'Hyperflurite',428,1), (16667,'Neo Mercurite',428,1), (16668,'Dysporite',428,1), (16669,'Ferrofluid',428,1),
 (17769,'Fluxed Condensates',428,1), (17959,'Vanadium Hafnite',428,1), (17960,'Prometium',428,1), (29659,'Unrefined Fluxed Condensates',428,1),
 (29660,'Unrefined Dysporite',428,1), (29661,'Unrefined Neo Mercurite',428,1), (29662,'Unrefined Prometium',428,1), (29663,'Unrefined Ferrofluid',428,1),
 (29664,'Unrefined Hyperflurite',428,1), (32821,'Unrefined Vanadium Hafnite',428,1), (32822,'Unrefined Platinum Technite',428,1), (32823,'Unrefined Solerium',428,1),
 (32824,'Unrefined Caesarium Cadmide',428,1), (32825,'Unrefined Hexite',428,1), (32826,'Unrefined Rolled Tungsten Alloy',428,1), (32827,'Unrefined Titanium Chromide',428,1),
 (32828,'Unrefined Fernite Alloy',428,1), (32829,'Unrefined Crystallite Alloy',428,1), (33336,'Thulium Hafnite',428,1), (33337,'Promethium Mercurite',428,1),
 (33338,'Unrefined Promethium Mercurite',428,1), (33339,'Unrefined Thulium Hafnite',428,1), (46166,'Caesarium Cadmide Reaction Formula',1888,1), (46169,'Crystallite Alloy Reaction Formula',1888,1),
 (46170,'Dysporite Reaction Formula',1888,1), (46171,'Fernite Alloy Reaction Formula',1888,1), (46172,'Ferrofluid Reaction Formula',1888,1), (46173,'Fluxed Condensates Reaction Formula',1888,1),
 (46174,'Hexite Reaction Formula',1888,1), (46175,'Hyperflurite Reaction Formula',1888,1), (46176,'Neo Mercurite Reaction Formula',1888,1), (46177,'Platinum Technite Reaction Formula',1888,1),
 (46178,'Rolled Tungsten Alloy Reaction Formula',1888,1), (46180,'Solerium Reaction Formula',1888,1), (46182,'Titanium Chromide Reaction Formula',1888,1), (46183,'Vanadium Hafnite Reaction Formula',1888,1),
 (46184,'Prometium Reaction Formula',1888,1), (46185,'Thulium Hafnite Reaction Formula',1888,1), (46186,'Promethium Mercurite Reaction Formula',1888,1), (46187,'Unrefined Vanadium Hafnite Reaction Formula',1888,1),
 (46188,'Unrefined Platinum Technite Reaction Formula',1888,1), (46189,'Unrefined Solerium Reaction Formula',1888,1), (46190,'Unrefined Caesarium Cadmide Reaction Formula',1888,1), (46191,'Unrefined Hexite Reaction Formula',1888,1),
 (46192,'Unrefined Rolled Tungsten Alloy Reaction Formula',1888,1), (46193,'Unrefined Titanium Chromide Reaction Formula',1888,1), (46194,'Unrefined Fernite Alloy Reaction Formula',1888,1), (46195,'Unrefined Crystallite Alloy Reaction Formula',1888,1),
 (46196,'Unrefined Hyperflurite Reaction Formula',1888,1), (46197,'Unrefined Ferrofluid Reaction Formula',1888,1), (46198,'Unrefined Prometium Reaction Formula',1888,1), (46199,'Unrefined Neo Mercurite Reaction Formula',1888,1),
 (46200,'Unrefined Dysporite Reaction Formula',1888,1), (46201,'Unrefined Fluxed Condensates Reaction Formula',1888,1), (46202,'Unrefined Thulium Hafnite Reaction Formula',1888,1), (46203,'Unrefined Promethium Mercurite Reaction Formula',1888,1)
 ON CONFLICT DO NOTHING;
-- BLUEPRINTS
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (46182,16654,200,10800,true), (46193,32827,1,21600,true), (46169,16655,200,10800,true), (46195,32829,1,21600,true),
 (46171,16656,200,10800,true), (46194,32828,1,21600,true), (46178,16657,200,10800,true), (46192,32826,1,21600,true),
 (46177,16662,200,10800,true), (46188,32822,1,21600,true), (46166,16663,200,10800,true), (46190,32824,1,21600,true),
 (46180,16664,200,10800,true), (46189,32823,1,21600,true), (46174,16665,200,10800,true), (46191,32825,1,21600,true),
 (46175,16666,200,10800,true), (46196,29664,1,21600,true), (46176,16667,200,10800,true), (46199,29661,1,21600,true),
 (46170,16668,200,10800,true), (46200,29660,1,21600,true), (46172,16669,200,10800,true), (46197,29663,1,21600,true),
 (46173,17769,200,10800,true), (46201,29659,1,21600,true), (46183,17959,200,10800,true), (46187,32821,1,21600,true),
 (46184,17960,200,10800,true), (46198,29662,1,21600,true), (46185,33336,200,10800,true), (46202,33339,1,21600,true),
 (46186,33337,200,10800,true), (46203,33338,1,21600,true)
 ON CONFLICT DO NOTHING;
-- MATERIALS
INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (46166,4312,5), (46166,16643,100), (46166,16647,100), (46169,4247,5),
 (46169,16640,100), (46169,16643,100), (46170,4247,5), (46170,16646,100),
 (46170,16650,100), (46171,4246,5), (46171,16639,100), (46171,16642,100),
 (46172,4246,5), (46172,16648,100), (46172,16650,100), (46173,4312,5),
 (46173,16651,100), (46173,16653,100), (46174,4051,5), (46174,16641,100),
 (46174,16644,100), (46175,4051,5), (46175,16642,100), (46175,16652,100),
 (46176,4247,5), (46176,16646,100), (46176,16651,100), (46177,4051,5),
 (46177,16644,100), (46177,16649,100), (46178,4051,5), (46178,16637,100),
 (46178,16644,100), (46180,4312,5), (46180,16641,100), (46180,16647,100),
 (46182,4312,5), (46182,16638,100), (46182,16641,100), (46183,4246,5),
 (46183,16642,100), (46183,16648,100), (46184,4312,5), (46184,16643,100),
 (46184,16652,100), (46185,4246,5), (46185,16648,100), (46185,16653,100),
 (46186,4247,5), (46186,16646,100), (46186,16652,100), (46187,4312,5),
 (46187,16638,100), (46187,16642,100), (46188,4247,5), (46188,16640,100),
 (46188,16644,100), (46189,4246,5), (46189,16639,100), (46189,16641,100),
 (46190,4246,5), (46190,16639,100), (46190,16643,100), (46191,4051,5),
 (46191,16634,100), (46191,16635,100), (46192,4051,5), (46192,16634,100),
 (46192,16637,100), (46193,4051,5), (46193,16635,100), (46193,16638,100),
 (46194,4246,5), (46194,16633,100), (46194,16639,100), (46195,4247,5),
 (46195,16636,100), (46195,16640,100), (46196,4051,5), (46196,16641,100),
 (46196,16642,100), (46197,4246,5), (46197,16643,100), (46197,16648,100),
 (46198,4312,5), (46198,16641,100), (46198,16643,100), (46199,4247,5),
 (46199,16644,100), (46199,16646,100), (46200,4247,5), (46200,16643,100),
 (46200,16646,100), (46201,4312,5), (46201,16642,100), (46201,16644,100),
 (46202,4246,5), (46202,16642,100), (46202,16648,100), (46203,4247,5),
 (46203,16641,100), (46203,16646,100)
 ON CONFLICT DO NOTHING;
-- REPROCESSING
INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
 (29659,17769,73), (29660,16646,173), (29660,16668,73), (29661,16646,173),
 (29661,16667,73), (29662,16643,173), (29662,17960,73), (29663,16648,173),
 (29663,16669,73), (29664,16642,173), (29664,16666,73), (32821,16642,164),
 (32821,17959,36), (32822,16644,164), (32822,16662,36), (32823,16641,164),
 (32823,16664,36), (32824,16643,164), (32824,16663,36), (32825,16665,36),
 (32826,16637,164), (32826,16657,36), (32827,16638,164), (32827,16654,36),
 (32828,16639,164), (32828,16656,36), (32829,16640,164), (32829,16655,36),
 (33338,16646,173), (33338,33337,73), (33339,16648,173), (33339,33336,73)
 ON CONFLICT DO NOTHING;
-- PHYSICS
INSERT INTO sde_type_physics(type_id,portion_size) VALUES
 (29659,1), (29660,1), (29661,1), (29662,1),
 (29663,1), (29664,1), (32821,1), (32822,1),
 (32823,1), (32824,1), (32825,1), (32826,1),
 (32827,1), (32828,1), (32829,1), (33338,1),
 (33339,1)
 ON CONFLICT DO NOTHING;
-- SYNTHETIC PARENT RECIPES (test-only)
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (93001,'Step7 Parent 200',1,1),(93002,'Step7 Parent 200 Blueprint',1,1), (93003,'Step7 Parent 201',1,1),(93004,'Step7 Parent 201 Blueprint',1,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (93002,93001,1,600,false),(93004,93003,1,600,false)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (93002,16667,200),(93004,16667,201)
 ON CONFLICT DO NOTHING;
-- STORED ESTIMATED VALUES (The Forge Mark) AND ADJUSTED PRICES
INSERT INTO market_item_prices(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,h_sell,h_buy,h_mid,
 flow_alpha,sell_trust,buy_trust,sell_near_orders,buy_near_orders,daily_volume_14d,confidence,source,updated_at)
SELECT 10000002,v.id,0,0,v.mark,0,0,0,0,0,0,0,0,0,0,0,'test','test',now()
FROM (VALUES
 (4051,18286.132215), (4246,18451.139140), (4247,19244.299621), (4312,18406.453230),
 (16633,395.837460), (16634,141.400000), (16635,165.400000), (16636,301.034638),
 (16637,1495.896897), (16638,598.546338), (16639,389.927214), (16640,622.585226),
 (16641,6049.677978), (16642,3261.161640), (16643,4846.129235), (16644,8183.547621),
 (16646,3366.000000), (16647,4870.280722), (16648,8632.613067), (16649,13039.020647),
 (16650,44356.576538), (16651,56359.237077), (16652,50782.886851), (16653,24048.732499),
 (16654,4729.976725), (16655,3933.000000), (16656,2749.455571), (16657,6336.864283),
 (16662,13296.363319), (16663,7876.308039), (16664,6361.357594), (16665,8994.003181),
 (16666,23790.000000), (16667,31839.305896), (16668,23669.844089), (16669,24904.614714),
 (17769,36705.015198), (17959,7444.118862), (17960,28247.185489), (29659,157100.000000),
 (29660,167700.000000), (29661,206200.000000), (29662,204900.000000), (29663,205200.000000),
 (29664,160800.000000), (32821,0.000000), (32822,144900.000000), (32823,0.000000),
 (32824,769096.968074), (32825,37250.000000), (32826,0.000000), (32827,47980.000000),
 (32828,139423.081244), (32829,35670.000000), (33336,17527.254147), (33337,27779.365188),
 (33338,166500.000000), (33339,206500.000000)
) v(id,mark)
ON CONFLICT(region_id,type_id) DO UPDATE SET mark=EXCLUDED.mark,updated_at=now();
INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES
 (4051,7867.831564,0), (4246,13144.353374,0), (4247,9667.275396,0), (4312,15277.773258,0),
 (16633,86.010673,0), (16634,182.647433,0), (16635,171.978237,0), (16636,304.286033,0),
 (16637,632.503476,0), (16638,643.913555,0), (16639,463.006624,0), (16640,877.894765,0),
 (16641,4055.119761,0), (16642,3409.783587,0), (16643,3274.466446,0), (16644,5427.521122,0),
 (16646,3214.916931,0), (16647,3168.752289,0), (16648,1908.695030,0), (16649,14638.530157,0),
 (16650,11369.798715,0), (16651,29059.768781,0), (16652,4982.943192,0), (16653,1793.836455,0),
 (16654,4441.490285,0), (16655,4229.732262,0), (16656,2115.180432,0), (16657,3751.615498,0),
 (16662,18523.740704,0), (16663,5268.527752,0), (16664,3595.946863,0), (16665,2951.752322,0),
 (16666,5790.601984,0), (16667,8116.143297,0), (16668,11779.329369,0), (16669,6277.216385,0),
 (17769,17161.854074,0), (17959,2605.677200,0), (17960,6273.044653,0), (29659,576528.174050,0),
 (29660,120786.548126,0), (29661,387486.533596,0), (29662,149743.855933,0), (29663,344506.906543,0),
 (29664,4043.380533,0), (32822,987703.021628,0), (32828,4035.496254,0), (33336,11527.310891,0),
 (33337,18923.872307,0)
 ON CONFLICT(type_id) DO UPDATE SET adjusted_price=EXCLUDED.adjusted_price;
-- Jita station quotes are fixture values separate from The Forge Mark.
INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,best_sell,updated_at)
SELECT 60003760,10000002,v.id,v.mark,v.mark,now()
FROM (VALUES
 (4051,18286.132215), (4246,18451.139140), (4247,19244.299621), (4312,18406.453230),
 (16633,395.837460), (16634,141.400000), (16635,165.400000), (16636,301.034638),
 (16637,1495.896897), (16638,598.546338), (16639,389.927214), (16640,622.585226),
 (16641,6049.677978), (16642,3261.161640), (16643,4846.129235), (16644,8183.547621),
 (16646,3366.000000), (16647,4870.280722), (16648,8632.613067), (16649,13039.020647),
 (16650,44356.576538), (16651,56359.237077), (16652,50782.886851), (16653,24048.732499),
 (16654,4729.976725), (16655,3933.000000), (16656,2749.455571), (16657,6336.864283),
 (16662,13296.363319), (16663,7876.308039), (16664,6361.357594), (16665,8994.003181),
 (16666,23790.000000), (16667,31839.305896), (16668,23669.844089), (16669,24904.614714),
 (17769,36705.015198), (17959,7444.118862), (17960,28247.185489), (29659,157100.000000),
 (29660,167700.000000), (29661,206200.000000), (29662,204900.000000), (29663,205200.000000),
 (29664,160800.000000), (32821,0.000000), (32822,144900.000000), (32823,0.000000),
 (32824,769096.968074), (32825,37250.000000), (32826,0.000000), (32827,47980.000000),
 (32828,139423.081244), (32829,35670.000000), (33336,17527.254147), (33337,27779.365188),
 (33338,166500.000000), (33339,206500.000000)
) v(id,mark)
ON CONFLICT(location_id,type_id) DO UPDATE SET best_buy=EXCLUDED.best_buy,best_sell=EXCLUDED.best_sell,updated_at=now();
