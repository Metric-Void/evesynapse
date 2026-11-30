-- Schema step 199: no stored top orders for made-up regions.
--
-- Universe (19900001) and Trade hubs (19900002) are merged books of
-- real regions' orders. Their book is held in memory and read at any
-- age, so their stored top orders were three quarters of every
-- write to market_book_orders for no reader. The sweep no longer
-- writes them; this removes the rows already there.

DELETE FROM market_book_orders WHERE region_id IN (19900001, 19900002);
