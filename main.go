package main

import (
	"archive/zip"
	"compress/flate"
	"fmt"
	"github.com/chai2010/webp"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/joho/godotenv"
)

var (
	quality    int
	removeExif bool
	removeOrig bool
	zipMethod  uint16
	zipLevel   int
	inputDir   string
	outputDir  string
	tempDir    string
)

func init() {
	// Загружаем .env
	if err := godotenv.Load(); err != nil {
		fmt.Println("⚠️ .env не найден, использую значения по умолчанию.")
	}

	// Парсим переменные
	q, _ := strconv.Atoi(os.Getenv("QUALITY"))
	re, _ := strconv.ParseBool(os.Getenv("REMOVE_EXIF"))
	ro, _ := strconv.ParseBool(os.Getenv("REMOVE_ORIG"))
	zmStr := strings.ToLower(os.Getenv("ZIP_METHOD"))

	quality = q
	removeExif = re
	removeOrig = ro
	// Устанавливаем метод сжатия (zip.Method)
	switch zmStr {
	case "deflate", "8":
		zipMethod = zip.Deflate
	case "store", "0":
		zipMethod = zip.Store
	default:
		zipMethod = zip.Deflate // значение по умолчанию
	}

	// Устанавливаем уровень сжатия
	zlStr := os.Getenv("ZIP_LEVEL")
	zipLevel = flate.BestCompression // значение по умолчанию
	if zlStr != "" {
		zl, err := strconv.Atoi(zlStr)
		if err == nil && zl >= 0 && zl <= 9 {
			zipLevel = zl
		} else {
			fmt.Printf("⚠️ Некорректное значение ZIP_LEVEL: %s. Используется значение по умолчанию.\n", zlStr)
		}
	}

	inputDir = os.Getenv("INPUT_DIR")
	outputDir = os.Getenv("OUTPUT_DIR")
	tempDir = os.Getenv("TEMP_DIR")
}

func main() {
	// Создаём выходную папку, если её нет
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		fmt.Println("Ошибка создания выходной папки:", err)
		return
	}

	// Получаем список всех .cbr файлов
	files, err := getCBRFiles(inputDir)
	if err != nil {
		fmt.Println("Ошибка получения списка .cbr файлов:", err)
		return
	}

	var wg sync.WaitGroup
	for _, cbrFile := range files {
		wg.Add(1)
		go func(cbrPath string) {
			defer wg.Done()
			if err := processCBRFile(cbrPath); err != nil {
				fmt.Printf("❌ Ошибка обработки %s: %v\n", cbrPath, err)
			} else {
				fmt.Printf("✅ Обработан файл: %s\n", cbrPath)
			}
		}(cbrFile)
	}
	wg.Wait()

	// Удаляем все zone.identifier файлы из входной папки
	if err := removeZoneIdentifiers(inputDir); err != nil {
		fmt.Println("Ошибка удаления zone.identifier:", err)
		return
	}

	fmt.Println("✅ Все .cbr файлы обработаны.")
}

// removeZoneIdentifiers удаляет все zone.identifier файлы из указанной директории
func removeZoneIdentifiers(dir string) error {
	var removed int
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), "Zone.Identifier") {
			fmt.Printf("Удалён Zone.Identifier файл: %s\n", path)
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("ошибка удаления файла %s: %v", path, err)
			}
			removed++
		}
		return nil
	})
	if removed == 0 {
		fmt.Println("Файлы Zone.Identifier не найдены.")
	}
	return err
}

// getCBRFiles возвращает список всех .cbr файлов в указанной директории
func getCBRFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.ToLower(filepath.Ext(d.Name())) == ".cbr" {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// processCBRFile обрабатывает один .cbr файл
func processCBRFile(cbrPath string) error {
	baseName := strings.TrimSuffix(filepath.Base(cbrPath), filepath.Ext(cbrPath))
	extractedDir := filepath.Join(tempDir, baseName+"_extracted")
	compressedCbr := filepath.Join(outputDir, baseName+".cbr")

	// Распаковка CBR
	if err := extractCBR(cbrPath, extractedDir); err != nil {
		return fmt.Errorf("ошибка распаковки: %v", err)
	}

	// Конвертация JPEG в WebP
	if err := convertImagesToWebP(extractedDir); err != nil {
		return fmt.Errorf("ошибка конвертации: %v", err)
	}

	// Создание нового CBR с максимальным сжатием
	if err := createCBR(extractedDir, compressedCbr); err != nil {
		return fmt.Errorf("ошибка создания CBR: %v", err)
	}

	// Удаление временной папки
	if err := os.RemoveAll(extractedDir); err != nil {
		return fmt.Errorf("ошибка удаления временной папки: %v", err)
	}

	return nil
}

// extractCBR распаковывает .cbr файл как .zip
func extractCBR(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("не удалось открыть архив: %v", err)
	}
	defer r.Close()

	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}

	for _, f := range r.File {
		path := filepath.Join(dest, f.Name)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, f.Mode()); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()

		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			return err
		}
		defer out.Close()

		if _, err := io.Copy(out, rc); err != nil {
			return err
		}
	}
	return nil
}

// convertImagesToWebP конвертирует все JPEG в папке в WebP
func convertImagesToWebP(rootDir string) error {
	return filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".jpg" && ext != ".jpeg" {
			return nil
		}

		webpPath := strings.TrimSuffix(path, ext) + ".webp"
		if err := convertToWebP(path, webpPath); err != nil {
			return fmt.Errorf("ошибка конвертации %s: %v", path, err)
		}

		if removeOrig {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("ошибка удаления оригинала %s: %v", path, err)
			}
		}
		return nil
	})
}

// convertToWebP конвертирует один JPEG-файл в WebP
func convertToWebP(jpegPath, webpPath string) error {
	file, err := os.Open(jpegPath)
	if err != nil {
		return err
	}
	defer file.Close()

	var img image.Image
	if removeExif {
		img, _, err = image.Decode(file)
	} else {
		img, err = jpeg.Decode(file)
	}
	if err != nil {
		return err
	}

	out, err := os.Create(webpPath)
	if err != nil {
		return err
	}
	defer out.Close()

	err = webp.Encode(out, img, &webp.Options{
		Lossless: false,
		Quality:  float32(quality),
	})
	return err
}

// createCBR создаёт новый CBR-архив с максимальным сжатием из WebP-файлов
func createCBR(sourceDir, outputCbr string) error {
	tempZip := outputCbr + ".tmp.zip"
	defer os.Remove(tempZip)

	zipFile, err := os.Create(tempZip)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)
	registerCompressor(zipWriter)

	err = filepath.Walk(sourceDir, func(filePath string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}

		if strings.ToLower(filepath.Ext(filePath)) != ".webp" {
			return nil
		}

		file, err := os.Open(filePath)
		if err != nil {
			return err
		}
		defer file.Close()

		relPath, err := filepath.Rel(sourceDir, filePath)
		if err != nil {
			return err
		}

		header := &zip.FileHeader{
			Name:   relPath,
			Method: zipMethod,
		}
		header.Modified = info.ModTime()

		writer, err := zipWriter.CreateHeader(header)
		if err != nil {
			return err
		}

		_, err = io.Copy(writer, file)
		return err
	})

	if err != nil {
		return err
	}

	if err := zipWriter.Close(); err != nil {
		return err
	}

	return os.Rename(tempZip, outputCbr)
}

// registerCompressor регистрирует кастомный компрессор с максимальным сжатием
func registerCompressor(zw *zip.Writer) {
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, zipLevel)
	})
}
