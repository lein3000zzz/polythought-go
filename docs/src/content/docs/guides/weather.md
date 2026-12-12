---
title: Weather
description: Forecasts from several models, and airports' readings, for the temperature markets.
---

Two nodes, under **Weather**, bring the weather into a workflow, for Polymarket's
temperature markets above all: **Weather forecast**, what several weather models expect,
and **Airport reading**, what the station a market resolves by reports now.

## Cities

Both nodes take a **City**: one of the cities Polymarket lists temperature markets for,
such as NYC, London or Seoul (Incheon). A city brings:

- the station its markets resolve by, such as LaGuardia (`KLGA`) for NYC;
- that station's coordinates, for the forecast;
- its time zone, whose dates the markets are for;
- its unit, °F for the US cities and °C elsewhere.

The list comes from the markets' own rules. A few cities resolve by something other than
their airport's reports, and their items say so under `note`: Hong Kong by the Hong Kong
Observatory, in tenths of a degree with the tenths dropped. Jinan's and Zhengzhou's
markets, none listed since October 2026, resolved in whole °C by Weather Underground and
NOAA.

Without a city, the forecast takes a **Latitude** and **Longitude**, and the reading a
**Station**, an airport's ICAO code. **Unit** is `city` to begin with: the city's, or °C
by hand.

A [Schedule](/docs/guides/concepts/#schedules) running at times of day takes a city too,
under **City's time zone**: `06:30` in Austin is 06:30 there all year.

## Weather forecast

The forecast goes on each item, under **Forecast field**, `forecast` unless you name
another. **Models** are those side by side: GFS, ECMWF and ICON to begin with, and GEM,
JMA, UKMO, Météo-France, MET Norway, KNMI, DMI, CMA, ECMWF's AIFS and 9 km HRES, NBM and
HRRR for the US, and `best`, Open-Meteo's own blend.

| Field | What it holds |
|---|---|
| `forecast.daily` | A day each, today first, **Days** of them, 3 unless you set up to 16. |
| `forecast.daily[0].high.gfs` | A model's high that day; `null` where it has none. |
| `forecast.daily[0].highMean`, `lowMean` | The models' highs and lows, averaged. |
| `forecast.hourly` | An hour each, with each model's `temp` and their `mean`, when **Hourly** is on. |
| `forecast.zone`, `unit` | The time zone the days are in, and `F` or `C`. |

So the models' mean high for today is `{{ forecast.daily[0].highMean }}`, ready to compare
with a market's bucket. Forecasts come from [Open-Meteo](https://open-meteo.com). Every
workflow asking for the same place and models within **Forecasts kept for** (10 minutes to
begin with, an admin's setting) shares one answer.

Open-Meteo's free API is for non-commercial use. An instance used commercially needs a
subscription: an admin puts its key under **Config → Weather → Open-Meteo key**, and
forecasts come from the customer API from then on.

## Airport reading

The station's latest report, its METAR from [aviationweather.gov](https://aviationweather.gov),
goes on each item under **Reading field**, `airport` unless you name another: `temp` in the
unit and `tempC`, `dewpoint`, `wind`, `observedAt` and the report as sent under `raw`.

`airport.today` is the local day so far, counted as the markets count it: routine reports
(METAR) only, special ones (SPECI) left out, in tenths of a degree Celsius where the report
gives them, through the city's day, or the **Time zone** you give a station by hand.

| Field | What it holds |
|---|---|
| `airport.today.high`, `low` | The highest and lowest so far, in the unit, to the tenth. |
| `airport.today.highC`, `lowC` | The same in °C. |
| `airport.today.highWhole`, `lowWhole` | The same in the whole degrees the markets resolve on. |
| `airport.today.reports` | How many routine reports it counted. |
| `airport.today.date` | The local day, like `2026-11-24`. |

A market's buckets are whole degrees, so `highWhole` is the one to hold against them. The
markets' rules make a reading whole like this:

- in °C, the nearest whole degree, a value ending in exactly half going up: 16.5 counts as
  17, and -8.5 as -8;
- in °F, the tenths of °C converted exactly first, then the same: 18.3 °C is 64.94 °F, so
  65, and -22.5 °C is -8.5 °F, so -8.

The tenths matter. Denver's high on 8 December 2026 came in a report reading `03/M11` in
its body and `T00331111` in its remarks: 3.3 °C, 37.94 °F, 38, and the market resolved in
38-39 °F. The body's whole 3 °C would have been 37.4 °F, 37.

A US station measures in whole °F, and its tenths of °C are that reading converted, so
`highWhole` there is the station's own reading. Stations elsewhere report whole °C, which
stay as they are. Hong Kong's markets go by the Observatory and drop its tenths, so its
`highWhole` takes the whole degree at or below: 29.9 °C counts as 29. A station by hand
takes the nearest, a half up.

## In a backtest

Both nodes read the weather as it was at the backtest's simulated time:

- **Weather forecast** gives the forecast as the models' runs issued it then, from
  Open-Meteo's earlier runs: up to a day older than the newest out then, and reaching today
  and the 5 days after. Each day's high and low are made of its hours, in the same zone.
- **Airport reading** gives the reports out by then, from aviationweather.gov for the last
  30 days and the Iowa Environmental Mesonet's archive before, with `today` and its whole
  degrees made from them as now.

They need no setting for it. [Backtests](/docs/guides/backtests/#weather) says how each is
read, and what it flags.

## When they fail

Both nodes only read, so a failure is tried again 3 more times to begin with: Open-Meteo or
aviationweather.gov busy, say. A place that is none, or a station that is not one, fails
at once. A station with no report in 30 hours fails its items, saying so.
