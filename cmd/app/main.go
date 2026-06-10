package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
)

// =========================================================================
// MODELS & CUSTOM PARSING
// =========================================================================

type CustomDate time.Time

const dateLayout = "01-2006"

func (cd *CustomDate) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), "\"")
	if s == "null" || s == "" {
		return nil
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return fmt.Errorf("invalid date format, expected MM-YYYY: %v", err)
	}
	*cd = CustomDate(t)
	return nil
}

func (cd CustomDate) MarshalJSON() ([]byte, error) {
	t := time.Time(cd)
	if t.IsZero() {
		return []byte("null"), nil
	}
	return []byte(fmt.Sprintf("\"%s\"", t.Format(dateLayout))), nil
}

func (cd CustomDate) Time() time.Time {
	return time.Time(cd)
}

type Subscription struct {
	ID          uuid.UUID   `json:"id"`
	ServiceName string      `json:"service_name"`
	Price       int         `json:"price"`
	UserID      uuid.UUID   `json:"user_id"`
	StartDate   CustomDate  `json:"start_date"`
	EndDate     *CustomDate `json:"end_date,omitempty"`
}

// =========================================================================
// REPOSITORY LAYER (DATABASE)
// =========================================================================

type Repository struct {
	db *sql.DB
}

func (r *Repository) Create(ctx context.Context, sub *Subscription) error {
	query := `INSERT INTO subscriptions (service_name, price, user_id, start_date, end_date) 
	          VALUES ($1, $2, $3, $4, $5) RETURNING id`

	var endDate interface{}
	if sub.EndDate != nil {
		endDate = sub.EndDate.Time()
	}

	return r.db.QueryRowContext(ctx, query, sub.ServiceName, sub.Price, sub.UserID, sub.StartDate.Time(), endDate).Scan(&sub.ID)
}

func (r *Repository) GetByID(ctx context.Context, id uuid.UUID) (*Subscription, error) {
	query := `SELECT id, service_name, price, user_id, start_date, end_date FROM subscriptions WHERE id = $1`
	row := r.db.QueryRowContext(ctx, query, id)

	var sub Subscription
	var tStart time.Time
	var tEnd sql.NullTime

	if err := row.Scan(&sub.ID, &sub.ServiceName, &sub.Price, &sub.UserID, &tStart, &tEnd); err != nil {
		return nil, err
	}

	sub.StartDate = CustomDate(tStart)
	if tEnd.Valid {
		cd := CustomDate(tEnd.Time)
		sub.EndDate = &cd
	}
	return &sub, nil
}

func (r *Repository) List(ctx context.Context) ([]Subscription, error) {
	query := `SELECT id, service_name, price, user_id, start_date, end_date FROM subscriptions`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subs []Subscription
	for rows.Next() {
		var sub Subscription
		var tStart time.Time
		var tEnd sql.NullTime
		if err := rows.Scan(&sub.ID, &sub.ServiceName, &sub.Price, &sub.UserID, &tStart, &tEnd); err != nil {
			return nil, err
		}
		sub.StartDate = CustomDate(tStart)
		if tEnd.Valid {
			cd := CustomDate(tEnd.Time)
			sub.EndDate = &cd
		}
		subs = append(subs, sub)
	}
	return subs, nil
}

func (r *Repository) Update(ctx context.Context, sub *Subscription) error {
	query := `UPDATE subscriptions SET service_name=$1, price=$2, user_id=$3, start_date=$4, end_date=$5 WHERE id=$6`
	var endDate interface{}
	if sub.EndDate != nil {
		endDate = sub.EndDate.Time()
	}
	_, err := r.db.ExecContext(ctx, query, sub.ServiceName, sub.Price, sub.UserID, sub.StartDate.Time(), endDate, sub.ID)
	return err
}

func (r *Repository) Delete(ctx context.Context, id uuid.UUID) error {
	query := `DELETE FROM subscriptions WHERE id = $1`
	_, err := r.db.ExecContext(ctx, query, id)
	return err
}

func (r *Repository) Aggregate(ctx context.Context, userID uuid.UUID, serviceName string, from, to time.Time) (int, error) {
	query := `SELECT COALESCE(SUM(price), 0) FROM subscriptions 
	          WHERE user_id = $1 AND start_date >= $2 AND start_date <= $3`

	args := []interface{}{userID, from, to}
	if serviceName != "" {
		query += " AND service_name = $4"
		args = append(args, serviceName)
	}

	var total int
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&total)
	return total, err
}

// =========================================================================
// HANDLER LAYER (CONTROLLERS)
// =========================================================================

type Handler struct {
	repo *Repository
}

func (h *Handler) CreateSubscription(w http.ResponseWriter, r *http.Request) {
	var sub Subscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		log.Printf("[ERROR] Failed to decode body: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := h.repo.Create(r.Context(), &sub); err != nil {
		log.Printf("[ERROR] DB insertion failed: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	log.Printf("[INFO] Created subscription %s for user %s", sub.ID, sub.UserID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(sub)
}

func (h *Handler) GetSubscription(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		http.Error(w, "Invalid UUID format", http.StatusBadRequest)
		return
	}

	sub, err := h.repo.GetByID(r.Context(), id)
	if err == sql.ErrNoRows {
		http.Error(w, "Subscription not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sub)
}

func (h *Handler) ListSubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := h.repo.List(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(subs)
}

func (h *Handler) UpdateSubscription(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		http.Error(w, "Invalid UUID format", http.StatusBadRequest)
		return
	}

	var sub Subscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sub.ID = id

	if err := h.repo.Update(r.Context(), &sub); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	log.Printf("[INFO] Updated subscription %s", id)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sub)
}

func (h *Handler) DeleteSubscription(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		http.Error(w, "Invalid UUID format", http.StatusBadRequest)
		return
	}

	if err := h.repo.Delete(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	log.Printf("[INFO] Deleted subscription %s", id)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) GetTotal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	userIDStr := q.Get("user_id")
	serviceName := q.Get("service_name")
	fromStr := q.Get("from")
	toStr := q.Get("to")

	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		http.Error(w, "Missing or invalid user_id UUID", http.StatusBadRequest)
		return
	}
	fromTime, err := time.Parse(dateLayout, fromStr)
	toTime, err := time.Parse(dateLayout, toStr)
	if err != nil {
		http.Error(w, "Invalid dates. Expected format: MM-YYYY", http.StatusBadRequest)
		return
	}

	total, err := h.repo.Aggregate(r.Context(), userID, serviceName, fromTime, toTime)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	log.Printf("[INFO] Aggregated total for user %s: %d RUB", userID, total)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"total_price": total})
}

// =========================================================================
// MAIN & INITIALIZATION
// =========================================================================

func main() {
	_ = godotenv.Load()

	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"), os.Getenv("DB_SSLMODE"),
	)

	log.Println("[INFO] Connecting to database...")
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatalf("Failed to open DB: %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatalf("Database is unreachable: %v", err)
	}

	// Простейший встроенный механизм миграций прямо в коде
	log.Println("[INFO] Applying database migrations...")
	migrationSQL, err := os.ReadFile("migrations/000001_init.sql")
	if err != nil {
		log.Fatalf("Failed to read migration file: %v", err)
	}
	if _, err := db.Exec(string(migrationSQL)); err != nil {
		log.Fatalf("Migration failed: %v", err)
	}

	repo := &Repository{db: db}
	h := &Handler{repo: repo}

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	r.Route("/subscriptions", func(r chi.Router) {
		r.Post("/", h.CreateSubscription)
		r.Get("/", h.ListSubscriptions)
		r.Get("/total", h.GetTotal)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", h.GetSubscription)
			r.Put("/", h.UpdateSubscription)
			r.Delete("/", h.DeleteSubscription)
		})
	})

	port := os.Getenv("SERVER_PORT")
	if port == "" {
		port = "8080"
	}

	log.Printf("[INFO] Server starting on port %s", port)
	if err := http.ListenAndServe(":"+port, r); err != nil {
		log.Fatalf("Server stopped: %v", err)
	}
}
