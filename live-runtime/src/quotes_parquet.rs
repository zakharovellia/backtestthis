//! Чтение котировок из Parquet-партиций, которые пишет maintenance:
//! <QUOTES_DIR>/<exchange>/<interval>/<symbol>/<YYYY-MM>.parquet.
//! Один месяц одного символа — десятки тысяч строк и меньше мегабайта,
//! поэтому файл читается целиком, а фильтр по времени применяется в памяти.

use std::fs::File;
use std::path::{Path, PathBuf};

use arrow_array::{Array, Float64Array, Int64Array};
use chrono::{DateTime, Datelike, NaiveDate, Utc};
use parquet::arrow::arrow_reader::ParquetRecordBatchReaderBuilder;

/// Одна свеча: (время в мс UTC, open, high, low, close, volume).
pub type QuoteBar = (i64, f64, f64, f64, f64, f64);

fn root() -> PathBuf {
    std::env::var("QUOTES_DIR")
        .ok()
        .filter(|value| !value.trim().is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("/var/lib/backtestthis/quotes"))
}

fn safe_name(value: &str) -> String {
    let mapped: String = value
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-') {
                c
            } else {
                '_'
            }
        })
        .collect();
    if mapped.is_empty() || mapped == "." || mapped == ".." {
        "_".to_string()
    } else {
        mapped
    }
}

/// Читает бары серии за включительный интервал [from_ms, to_ms].
/// Серия без партиций — не ошибка, а пустой ответ.
pub fn read_bars(
    exchange: &str,
    interval: &str,
    symbol: &str,
    from_ms: i64,
    to_ms: i64,
) -> Result<Vec<QuoteBar>, String> {
    if to_ms < from_ms {
        return Ok(Vec::new());
    }
    let dir = root()
        .join(safe_name(exchange))
        .join(safe_name(interval))
        .join(safe_name(symbol));
    let entries = match std::fs::read_dir(&dir) {
        Ok(entries) => entries,
        Err(err) if err.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(err) => return Err(format!("{}: {err}", dir.display())),
    };
    let from = DateTime::<Utc>::from_timestamp_millis(from_ms)
        .ok_or_else(|| format!("некорректное начало диапазона {from_ms}"))?;
    let to = DateTime::<Utc>::from_timestamp_millis(to_ms)
        .ok_or_else(|| format!("некорректный конец диапазона {to_ms}"))?;
    let (from_ym, to_ym) = ((from.year(), from.month()), (to.year(), to.month()));

    let mut files: Vec<PathBuf> = entries
        .filter_map(|entry| entry.ok().map(|entry| entry.path()))
        .filter(|path| {
            path.extension().and_then(|ext| ext.to_str()) == Some("parquet")
                && path
                    .file_stem()
                    .and_then(|stem| stem.to_str())
                    .map(|stem| in_range(stem, from_ym, to_ym))
                    .unwrap_or(false)
        })
        .collect();
    files.sort();

    let mut bars = Vec::new();
    for file in files {
        read_file(&file, from_ms, to_ms, &mut bars)?;
    }
    Ok(bars)
}

/// in_range сообщает, попадает ли месяц файла (YYYY-MM) в диапазон месяцев.
fn in_range(stem: &str, from_ym: (i32, u32), to_ym: (i32, u32)) -> bool {
    match NaiveDate::parse_from_str(&format!("{stem}-01"), "%Y-%m-%d") {
        Ok(date) => {
            let ym = (date.year(), date.month());
            ym >= from_ym && ym <= to_ym
        }
        Err(_) => false,
    }
}

fn read_file(path: &Path, from_ms: i64, to_ms: i64, out: &mut Vec<QuoteBar>) -> Result<(), String> {
    let file = File::open(path).map_err(|err| format!("{}: {err}", path.display()))?;
    let builder = ParquetRecordBatchReaderBuilder::try_new(file)
        .map_err(|err| format!("{}: {err}", path.display()))?;
    let (i_time, i_open, i_high, i_low, i_close, i_volume) = {
        let schema = builder.schema();
        let index = |name: &str| {
            schema
                .index_of(name)
                .map_err(|err| format!("{}: колонка {name}: {err}", path.display()))
        };
        (
            index("time")?,
            index("open")?,
            index("high")?,
            index("low")?,
            index("close")?,
            index("volume")?,
        )
    };
    let reader = builder
        .build()
        .map_err(|err| format!("{}: {err}", path.display()))?;
    for batch in reader {
        let batch = batch.map_err(|err| format!("{}: {err}", path.display()))?;
        let times = batch
            .column(i_time)
            .as_any()
            .downcast_ref::<Int64Array>()
            .ok_or_else(|| format!("{}: колонка time не int64", path.display()))?;
        let open = float_column(&batch, i_open, path, "open")?;
        let high = float_column(&batch, i_high, path, "high")?;
        let low = float_column(&batch, i_low, path, "low")?;
        let close = float_column(&batch, i_close, path, "close")?;
        let volume = float_column(&batch, i_volume, path, "volume")?;
        for i in 0..batch.num_rows() {
            if times.is_null(i)
                || open.is_null(i)
                || high.is_null(i)
                || low.is_null(i)
                || close.is_null(i)
            {
                continue;
            }
            let ts = times.value(i);
            if ts < from_ms || ts > to_ms {
                continue;
            }
            let (o, h, l, c) = (open.value(i), high.value(i), low.value(i), close.value(i));
            if !o.is_finite() || !h.is_finite() || !l.is_finite() || !c.is_finite() {
                continue;
            }
            let vol = if volume.is_null(i) || !volume.value(i).is_finite() {
                0.0
            } else {
                volume.value(i)
            };
            out.push((ts, o, h, l, c, vol));
        }
    }
    Ok(())
}

fn float_column<'a>(
    batch: &'a arrow_array::RecordBatch,
    index: usize,
    path: &Path,
    name: &str,
) -> Result<&'a Float64Array, String> {
    batch
        .column(index)
        .as_any()
        .downcast_ref::<Float64Array>()
        .ok_or_else(|| format!("{}: колонка {name} не float64", path.display()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn safe_names_stay_one_path_element() {
        assert_eq!(safe_name("BR@MISX/.."), "BR_MISX_..");
        assert_eq!(safe_name("BTCUSDT"), "BTCUSDT");
        assert_eq!(safe_name(""), "_");
        assert!(!safe_name("a/b").contains('/'));
    }

    #[test]
    fn month_range_matches_partition_names() {
        assert!(in_range("2026-01", (2026, 1), (2026, 2)));
        assert!(!in_range("2025-12", (2026, 1), (2026, 2)));
        assert!(!in_range("2026-03", (2026, 1), (2026, 2)));
        assert!(!in_range("garbage", (2026, 1), (2026, 2)));
    }

    #[test]
    fn read_file_skips_null_or_non_finite_ohlc_and_defaults_null_volume() {
        use std::sync::Arc;

        use arrow_array::RecordBatch;
        use arrow_schema::{DataType, Field, Schema};
        use parquet::arrow::ArrowWriter;

        let dir = std::env::temp_dir().join(format!(
            "quotes_parquet_test_{}_{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap_or_default()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("2026-01.parquet");

        let schema = Arc::new(Schema::new(vec![
            Field::new("time", DataType::Int64, true),
            Field::new("open", DataType::Float64, true),
            Field::new("high", DataType::Float64, true),
            Field::new("low", DataType::Float64, true),
            Field::new("close", DataType::Float64, true),
            Field::new("volume", DataType::Float64, true),
        ]));
        let batch = RecordBatch::try_new(
            schema.clone(),
            vec![
                Arc::new(Int64Array::from(vec![
                    Some(1000),
                    Some(2000),
                    Some(3000),
                    Some(4000),
                ])),
                Arc::new(Float64Array::from(vec![
                    Some(10.0),
                    None,
                    Some(f64::NAN),
                    Some(40.0),
                ])),
                Arc::new(Float64Array::from(vec![
                    Some(12.0),
                    Some(22.0),
                    Some(32.0),
                    Some(42.0),
                ])),
                Arc::new(Float64Array::from(vec![
                    Some(9.0),
                    Some(19.0),
                    Some(29.0),
                    Some(39.0),
                ])),
                Arc::new(Float64Array::from(vec![
                    Some(11.0),
                    Some(21.0),
                    Some(31.0),
                    Some(41.0),
                ])),
                Arc::new(Float64Array::from(vec![
                    Some(100.0),
                    Some(200.0),
                    Some(300.0),
                    None,
                ])),
            ],
        )
        .unwrap();

        {
            let file = File::create(&path).unwrap();
            let mut writer = ArrowWriter::try_new(file, schema, None).unwrap();
            writer.write(&batch).unwrap();
            writer.close().unwrap();
        }

        let mut bars = Vec::new();
        read_file(&path, 0, 5000, &mut bars).unwrap();
        let _ = std::fs::remove_dir_all(&dir);

        assert_eq!(
            bars,
            vec![
                (1000, 10.0, 12.0, 9.0, 11.0, 100.0),
                (4000, 40.0, 42.0, 39.0, 41.0, 0.0),
            ]
        );
    }
}
