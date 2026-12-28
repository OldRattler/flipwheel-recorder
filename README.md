# FlipWheel recorder

Saves the WoW Forever auction list of one auction house whenever Blizzard publishes a new one, about once an hour.
It keeps estimated sales and price history for every item and suffix, for the FlipWheel addon.

- `recorder.json` says which auction house is recorded.
- The results are on the `data` branch, with yesterday's copy on `backup`. Don't delete either one.
- Each run's result is under the Actions tab.

Auction data comes from Blizzard's Game Data API. Item and suffix names: Data by [Umbral Market](https://umbralmarket.com/forever).
Not affiliated with Blizzard.
