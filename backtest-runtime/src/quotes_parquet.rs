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
            if times.is_null(i) {
                continue;
            }
            let ts = times.value(i);
            if ts < from_ms || ts > to_ms {
                continue;
            }
            out.push((
                ts,
                open.value(i),
                high.value(i),
                low.value(i),
                close.value(i),
                volume.value(i),
            ));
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
}
